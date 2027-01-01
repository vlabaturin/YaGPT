package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

type scheduledAlarm struct {
	ID           string `json:"id"`
	DueAt        string `json:"due_at"`
	Kind         string `json:"kind"`
	Acknowledged bool   `json:"acknowledged"`
	Played       bool   `json:"played"`
	// Local five-minute deadline while waiting for Core to confirm the new due_at.
	SnoozeUntil            string `json:"snooze_until,omitempty"`
	Paused                 bool   `json:"paused,omitempty"`
	PausedRemainingSeconds int64  `json:"paused_remaining_seconds,omitempty"`
}

var errAlarmSnoozed = errors.New("alarm snoozed")

const (
	alarmMaxDuration    = 10 * time.Minute
	alarmRampDuration   = 30 * time.Second
	alarmSnoozeDuration = 5 * time.Minute
)

type alarmCache struct {
	Alarms []scheduledAlarm `json:"alarms"`
}

func loadCache(path string) alarmCache {
	f, e := os.Open(path)
	if e != nil {
		return alarmCache{}
	}
	defer f.Close()
	b, e := bounded(f, 1<<20)
	var a alarmCache
	if e != nil || json.Unmarshal(b, &a) != nil || len(a.Alarms) > 1000 {
		return alarmCache{}
	}
	return a
}
func saveCache(path string, a alarmCache) error {
	b, e := json.Marshal(a)
	if e != nil {
		return e
	}
	old, _ := os.ReadFile(path)
	if !bytes.Equal(old, b) {
		if e := atomicWrite(path, b); e != nil {
			return e
		}
	}
	dir, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}
func mergeCache(old alarmCache, next []scheduledAlarm) alarmCache {
	history := make(map[occurrence]scheduledAlarm, len(old.Alarms))
	for _, a := range old.Alarms {
		history[a.key()] = a
	}
	out := alarmCache{Alarms: []scheduledAlarm{}}
	seen := map[occurrence]bool{}
	for _, a := range next {
		k := a.key()
		if seen[k] || a.ID == "" {
			continue
		}
		seen[k] = true
		if !a.Acknowledged {
			a.Played, a.SnoozeUntil = history[k].Played, history[k].SnoozeUntil
			out.Alarms = append(out.Alarms, a)
		}
	}
	return out
}

type occurrence struct{ id, due string }

func (a scheduledAlarm) key() occurrence { return occurrence{a.ID, a.DueAt} }

const alarmGrace = 30 * time.Minute

func (c *client) ackAlarm(ctx context.Context, a scheduledAlarm) error {
	q := url.Values{"due_at": {a.DueAt}}
	return c.json(ctx, "POST", "/alarms/"+url.PathEscape(a.ID)+"/ack?"+q.Encode(), nil, nil)
}

func (a scheduledAlarm) deadline() (time.Time, error) {
	if a.SnoozeUntil != "" {
		return time.Parse(time.RFC3339Nano, a.SnoozeUntil)
	}
	return time.Parse(time.RFC3339Nano, a.DueAt)
}

func (c *client) snoozeAlarm(ctx context.Context, a scheduledAlarm) (scheduledAlarm, error) {
	var next scheduledAlarm
	until, e := a.deadline()
	if e != nil || !until.After(time.Now()) {
		return next, errors.New("snooze expired")
	}
	seconds := max(1, min(int(alarmSnoozeDuration/time.Second), int((time.Until(until)+time.Second-1)/time.Second)))
	body := map[string]any{"seconds": seconds, "due_at": a.DueAt}
	if e = c.json(ctx, "POST", "/alarms/"+url.PathEscape(a.ID)+"/snooze", body, &next); e != nil {
		return next, e
	}
	due, e := time.Parse(time.RFC3339Nano, next.DueAt)
	prior, parseErr := time.Parse(time.RFC3339Nano, a.DueAt)
	if e != nil || parseErr != nil || next.ID != a.ID || next.Kind != a.Kind || next.Acknowledged || !due.After(prior) {
		return scheduledAlarm{}, errors.New("invalid snooze response")
	}
	next.SnoozeUntil, next.Played = "", false
	return next, nil
}

func (c *client) cancelTimer(ctx context.Context, a scheduledAlarm) error {
	if a.Kind != "timer" {
		return errors.New("invalid timer occurrence")
	}
	return c.cancelOccurrence(ctx, a, "таймер")
}

func (c *client) cancelScheduled(ctx context.Context, a scheduledAlarm) error {
	if a.Kind == "timer" {
		return c.cancelTimer(ctx, a)
	}
	if a.Kind != "alarm" {
		return errors.New("invalid alarm occurrence")
	}
	return c.cancelOccurrence(ctx, a, "будильник")
}

func (c *client) cancelOccurrence(ctx context.Context, a scheduledAlarm, noun string) error {
	// Device tokens cannot DELETE alarms. Never cancel an unqualified
	// "nearest" event, even if the cached event vanished during recognition.
	if !validControlOccurrence(a) {
		return errors.New("invalid schedule occurrence")
	}
	body := map[string]any{"text": "отмени " + noun + " " + a.ID, "execute": true, "occurrence": map[string]string{"id": a.ID, "due_at": a.DueAt}}
	var reply struct {
		Executed bool
		Intent   string
	}
	if e := c.json(ctx, "POST", "/commands", body, &reply); e != nil {
		return e
	}
	if !reply.Executed || reply.Intent != a.Kind+"_cancel" {
		return errors.New("schedule cancellation not confirmed")
	}
	return nil
}

func (c *client) pauseAlarm(ctx context.Context, a scheduledAlarm) error {
	return c.json(ctx, "POST", "/alarms/"+url.PathEscape(a.ID)+"/pause?due_at="+url.QueryEscape(a.DueAt), nil, nil)
}

func (c *client) resumeAlarm(ctx context.Context, a scheduledAlarm) (scheduledAlarm, error) {
	var next scheduledAlarm
	if err := c.json(ctx, "POST", "/alarms/"+url.PathEscape(a.ID)+"/resume?due_at="+url.QueryEscape(a.DueAt), nil, &next); err != nil {
		return scheduledAlarm{}, err
	}
	due, err := time.Parse(time.RFC3339Nano, next.DueAt)
	if err != nil || due.IsZero() || next.Kind != "timer" || next.ID != a.ID || next.Paused || next.Acknowledged {
		return scheduledAlarm{}, errors.New("invalid resumed timer")
	}
	next.Played, next.SnoozeUntil = false, ""
	return next, nil
}

// runAlarm owns the speaker until the occurrence is stopped, snoozed or times
// out after ten minutes. The melody repeats and volume ramps from 0 to the
// configured category level (alarm or timer).
func (c *client) runAlarm(ctx context.Context, a scheduledAlarm) error {
	ctx, release, e := c.focus.take(ctx, focusPriorityAlarm)
	if e != nil {
		return e
	}
	defer release()
	unlock, e := c.lockForSignal(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	logInfof("alarm start: kind=%s", a.Kind)
	cmdPath := filepath.Join(c.cfg.StateDir, "alarm-command")
	_ = os.Remove(cmdPath)
	defer os.Remove(cmdPath)
	marker := filepath.Join(c.cfg.StateDir, "alarm-active")
	if e = atomicWrite(marker, []byte(a.Kind+" "+a.ID+" "+a.DueAt+"\n")); e != nil {
		logWarnf("alarm: cannot set ringing marker")
	}
	defer os.Remove(marker)
	var tone []byte
	target := "alarm"
	if a.Kind == "timer" {
		tone = timerToneWAV()
		target = "timer"
	} else {
		tone = alarmToneWAV(c.currentAlarmTone())
	}
	return playAlarmLoop(ctx, cmdPath, a.Kind, categoryVolume(c.cfg.StateDir, target), func(ctx context.Context, pct int) error {
		return playAtVolume(ctx, tone, pct)
	})
}

// A command can interrupt a tone, not just the gap between two tones.
// Only the scheduler persists results and contacts Core. External
// cancellation (shutdown or replacement) must never look like "stop".
func playAlarmLoop(parent context.Context, cmdPath, kind string, target int, playTone func(context.Context, int) error) error {
	ctx, cancel := context.WithTimeout(parent, alarmMaxDuration)
	ring, end := context.WithCancelCause(ctx)
	done := make(chan struct{})
	stopped := errors.New("alarm stopped")
	go func() {
		defer close(done)
		ticker := time.NewTicker(80 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ring.Done():
				return
			case <-ticker.C:
				if b, e := os.ReadFile(cmdPath); e == nil {
					_ = os.Remove(cmdPath)
					switch strings.TrimSpace(string(b)) {
					case "stop":
						end(stopped)
						return
					case "pause", "snooze":
						end(errAlarmSnoozed)
						return
					}
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	start := time.Now()
	for ring.Err() == nil {
		pct := target
		if elapsed := time.Since(start); kind != "timer" && elapsed < alarmRampDuration {
			pct = int(time.Duration(target) * elapsed / alarmRampDuration)
		}
		part, stop := context.WithTimeout(ring, 10*time.Second)
		err := playTone(part, pct)
		stop()
		if err != nil && ring.Err() == nil {
			return err
		}
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	switch context.Cause(ring) {
	case stopped, context.DeadlineExceeded:
		return nil
	default:
		return context.Cause(ring)
	}
}

func (c *client) lockForSignal(ctx context.Context) (func(), error) {
	unlock, e := audioLock(c.cfg.StateDir)
	if e == nil {
		return unlock, nil
	}
	// Only the YaGPT-owned player can be stopped. Never touch native daemons.
	ctrl, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	_, _ = controlOwnedPlayback(ctrl, c.cfg.StateDir, "playback_stop")
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return audioLock(c.cfg.StateDir)
}

// A tool may commit a short timer before the reply starts playing.
// Coalesce refresh requests; never let a slow/offline scheduler block audio.
func (c *client) refreshAlarms() {
	select {
	case c.alarmRefresh <- struct{}{}:
	default:
	}
}

type alarmIO struct {
	refresh         <-chan struct{}
	now             func() time.Time
	fetch           func(context.Context) ([]scheduledAlarm, error)
	ack, play, warn func(context.Context, scheduledAlarm) error
	snooze          func(context.Context, scheduledAlarm) (scheduledAlarm, error)
	remove          func(context.Context, scheduledAlarm) error
	pause           func(context.Context, scheduledAlarm) error
	resume          func(context.Context, scheduledAlarm) (scheduledAlarm, error)
	save            func(alarmCache) error
	commandPath     string
	retry           time.Duration
}

func (c *client) alarmIO(path string) alarmIO {
	return alarmIO{now: time.Now, retry: time.Second, refresh: c.alarmRefresh,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) {
			var alarms []scheduledAlarm
			e := c.json(ctx, "GET", "/alarms", nil, &alarms)
			if len(alarms) > 1000 {
				return nil, errors.New("alarm snapshot exceeds limit")
			}
			return alarms, e
		},
		ack: func(ctx context.Context, a scheduledAlarm) error {
			return c.ackAlarm(ctx, a)
		},
		play: func(ctx context.Context, a scheduledAlarm) error {
			return c.runAlarm(ctx, a)
		},
		warn: func(ctx context.Context, a scheduledAlarm) error {
			ctx, release, e := c.focus.take(ctx, focusPriorityNotice)
			if e != nil {
				return e
			}
			defer release()
			unlock, e := c.lockForSignal(ctx)
			if e != nil {
				return e
			}
			defer unlock()
			return playAtVolume(ctx, timerSoonToneWAV(), categoryVolume(c.cfg.StateDir, "timer"))
		},
		snooze:      c.snoozeAlarm,
		remove:      c.cancelScheduled,
		pause:       func(ctx context.Context, a scheduledAlarm) error { return c.pauseAlarm(ctx, a) },
		resume:      c.resumeAlarm,
		commandPath: filepath.Join(c.cfg.StateDir, "alarm-command"),
		save:        func(cache alarmCache) error { return saveCache(path, cache) }}
}

type alarmResult struct {
	kind     string
	key      occurrence
	snapshot []scheduledAlarm
	err      error
}

// A paused timer is not a candidate for another pause, and a running
// timer must not shadow a paused timer when the user asks to resume it.
func timerTarget(cache alarmCache, cmd string) (scheduledAlarm, bool) {
	var target scheduledAlarm
	found := false
	for _, a := range cache.Alarms {
		if a.Kind != "timer" || a.Acknowledged || a.Played {
			continue
		}
		if cmd == "resume" && !a.Paused || (cmd == "pause" || cmd == "snooze") && a.Paused {
			continue
		}
		t, e := a.deadline()
		current, _ := target.deadline()
		if e == nil && (!found || t.Before(current)) {
			target, found = a, true
		}
	}
	return target, found
}

// Cached deadlines and network operations do not share a blocking loop. This
// goroutine alone owns cache, retries, and in-flight occurrence identities.
func scheduleAlarms(parent context.Context, cache alarmCache, interval time.Duration, io alarmIO) {
	ctx, cancel := context.WithCancel(parent)
	var workers sync.WaitGroup

	// One worker of each kind. Shutdown can wait even with all results pending.
	results := make(chan alarmResult, 6)
	start := func(kind string, a scheduledAlarm, timeout time.Duration, op func(context.Context) ([]scheduledAlarm, error)) context.CancelFunc {
		c, stop := context.WithTimeout(ctx, timeout)
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer stop()
			rows, e := op(c)
			results <- alarmResult{kind, a.key(), rows, e}
		}()
		return stop
	}
	var nextFetch, nextSave time.Time
	var fetching, playing, acking, warning, dirty bool
	var editing, snoozing, discardFetch bool
	var editKey occurrence
	boot := io.now()
	refresh := func() {
		nextFetch = time.Time{}
		if fetching {
			discardFetch = true
		}
	}
	// Timers already expired at boot are not replayed. A timer that actually
	// expires while the first fetch is blocked must still ring.
	expireTimers := func(rows []scheduledAlarm) {
		for i, a := range rows {
			if a.Kind != "timer" || a.Paused || a.Played || a.SnoozeUntil != "" {
				continue
			}
			if due, e := a.deadline(); e == nil && !due.After(boot) {
				rows[i].Played = true
				dirty = true
			}
		}
	}
	expireTimers(cache.Alarms)
	var activeOccurrence occurrence
	var stopActive context.CancelFunc
	recordPlayback := func(k occurrence, err error) {
		for i, a := range cache.Alarms {
			if a.key() == k {
				switch {
				case errors.Is(err, errAlarmSnoozed):
					cache.Alarms[i].SnoozeUntil = io.now().Add(alarmSnoozeDuration).UTC().Format(time.RFC3339Nano)
				case err == nil:
					cache.Alarms[i].Played = true
					cache.Alarms[i].SnoozeUntil = ""
				default:
					return
				}
				dirty = true
				return
			}
		}
	}
	defer func() {
		cancel()
		workers.Wait()
		close(results)
		for r := range results {
			if r.kind == "play" {
				recordPlayback(r.key, r.err)
			}
		}
		if dirty {
			if e := io.save(cache); e != nil {
				logWarnf("alarm cache was not saved during shutdown")
			}
		}
	}()
	playRetry := map[occurrence]time.Time{}
	ackRetry := map[occurrence]time.Time{}
	acked := map[occurrence]bool{}
	warned := map[occurrence]bool{}
	warnRetry := map[occurrence]time.Time{}
	snoozeRetry := map[occurrence]time.Time{}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	poll := time.NewTicker(500 * time.Millisecond)
	defer poll.Stop()
	for ctx.Err() == nil {
		now := io.now()
		if !playing && !editing && io.commandPath != "" {
			if raw, e := os.ReadFile(io.commandPath); e == nil {
				_ = os.Remove(io.commandPath)
				cmd := strings.TrimSpace(string(raw))
				target, ok := timerTarget(cache, cmd)
				var op func(context.Context, scheduledAlarm) error
				switch cmd {
				case "pause", "snooze":
					cmd = "pause"
					op = io.pause
				case "resume":
					if ok && io.resume != nil {
						editing, editKey = true, target.key()
						start(cmd, target, 2*time.Second, func(c context.Context) ([]scheduledAlarm, error) {
							next, e := io.resume(c, target)
							return []scheduledAlarm{next}, e
						})
					}
				default:
					// A late or unqualified ring "stop" must never cancel a
					// different timer. Only an exact, current occurrence may.
					if a, found := resolveNamedStop(cache, cmd); found {
						target, ok, cmd, op = a, true, "stop", io.remove
					}
				}
				if ok && op != nil {
					editing, editKey = true, target.key()
					start(cmd, target, 2*time.Second, func(c context.Context) ([]scheduledAlarm, error) { return nil, op(c, target) })
				}
			}
		}
		if !fetching && !nextFetch.After(now) {
			fetching = true
			start("fetch", scheduledAlarm{}, 2*time.Second, io.fetch)
		}
		if dirty && !nextSave.After(now) {
			if e := io.save(cache); e == nil {
				dirty = false
			} else {
				nextSave = now.Add(io.retry)
			}
		}
		var wake time.Time
		consider := func(t time.Time) {
			if wake.IsZero() || t.Before(wake) {
				wake = t
			}
		}
		if !fetching {
			consider(nextFetch)
		}
		if dirty {
			consider(nextSave)
		}
		for _, a := range cache.Alarms {
			if a.Acknowledged {
				continue
			}
			if a.Paused {
				continue
			}
			k := a.key()
			if editing && k == editKey {
				continue
			}
			due, e := a.deadline()
			if e != nil {
				continue
			}
			if a.Played {
				if acking || acked[k] || dirty {
					continue
				}
				if t := ackRetry[k]; t.After(now) {
					consider(t)
					continue
				}
				acking = true
				start("ack", a, 2*time.Second, func(c context.Context) ([]scheduledAlarm, error) { return nil, io.ack(c, a) })
			} else {
				if a.SnoozeUntil != "" && due.After(now) {
					consider(due)
					if !snoozing && !dirty && io.snooze != nil {
						if retry := snoozeRetry[k]; retry.After(now) {
							consider(retry)
						} else {
							snoozing = true
							start("snooze", a, 2*time.Second, func(c context.Context) ([]scheduledAlarm, error) {
								next, e := io.snooze(c, a)
								return []scheduledAlarm{next}, e
							})
						}
					}
					continue
				}
				if a.Kind == "timer" && io.warn != nil && !warned[k] && !warning && !playing {
					warnAt := due.Add(-10 * time.Second)
					if t := warnRetry[k]; t.After(warnAt) {
						warnAt = t
					}
					if warnAt.After(now) {
						consider(warnAt)
					} else if due.After(now) {
						warning = true
						start("warn", a, 5*time.Second, func(c context.Context) ([]scheduledAlarm, error) { return nil, io.warn(c, a) })
					}
				}
				if playing || now.Sub(due) > alarmGrace {
					continue
				}
				if t := playRetry[k]; t.After(due) {
					due = t
				}
				if due.After(now) {
					consider(due)
					continue
				}
				logInfof("alarm due: kind=%s", a.Kind)
				playing = true
				activeOccurrence = k
				stopActive = start("play", a, alarmMaxDuration+time.Minute, func(c context.Context) ([]scheduledAlarm, error) { return nil, io.play(c, a) })
			}
		}
		var tick <-chan time.Time
		if !wake.IsZero() {
			timer.Reset(wake.Sub(io.now()))
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-poll.C:
		case <-io.refresh:
			refresh()
		case r := <-results:
			now = io.now()
			switch r.kind {
			case "fetch":
				fetching = false
				if discardFetch {
					discardFetch = false
					nextFetch = now
					break
				}
				nextFetch = now.Add(interval)
				if r.err == nil {
					next := mergeCache(cache, r.snapshot)
					expireTimers(next.Alarms)
					if !slices.Equal(cache.Alarms, next.Alarms) {
						cache = next
						dirty = true
					}
					live := map[occurrence]bool{}
					for _, a := range cache.Alarms {
						if !a.Paused {
							live[a.key()] = true
						}
					}
					if playing && !live[activeOccurrence] {
						stopActive()
					}
					for _, m := range []map[occurrence]time.Time{playRetry, ackRetry, warnRetry, snoozeRetry} {
						for k := range m {
							if !live[k] {
								delete(m, k)
							}
						}
					}
					for k := range acked {
						if !live[k] {
							delete(acked, k)
						}
					}
					for k := range warned {
						if !live[k] {
							delete(warned, k)
						}
					}
				}
			case "play":
				playing = false
				if r.err != nil && !errors.Is(r.err, errAlarmSnoozed) {
					if !errors.Is(r.err, context.Canceled) {
						logWarnf("alarm playback unavailable; retry scheduled")
					}
					playRetry[r.key] = now.Add(io.retry)
				} else {
					recordPlayback(r.key, r.err)
					delete(warned, r.key)
					delete(snoozeRetry, r.key)
				}
			case "snooze":
				snoozing = false
				if r.err == nil {
					for i, a := range cache.Alarms {
						if a.key() == r.key && a.SnoozeUntil != "" {
							cache.Alarms[i] = r.snapshot[0]
							dirty = true
						}
					}
					refresh()
				} else {
					snoozeRetry[r.key] = now.Add(interval)
					logWarnf("alarm: snooze saved locally; sync pending")
				}
			case "stop", "pause", "resume":
				editing = false
				if r.err == nil {
					for i, a := range cache.Alarms {
						if a.key() != r.key {
							continue
						}
						switch r.kind {
						case "stop":
							cache.Alarms = slices.Delete(cache.Alarms, i, i+1)
						case "pause":
							due, _ := a.deadline()
							cache.Alarms[i].Paused = true
							cache.Alarms[i].PausedRemainingSeconds = max(1, int64(due.Sub(now)/time.Second))
						case "resume":
							// The receipt is also the exact ACK identity. Do not
							// invent a different due_at from the local network latency.
							cache.Alarms[i] = r.snapshot[0]
						}
						dirty = true
						break
					}
				} else {
					logWarnf("schedule command not confirmed")
				}
				refresh()
			case "warn":
				warning = false
				if r.err == nil {
					warned[r.key] = true
				} else {
					warnRetry[r.key] = now.Add(io.retry)
				}
			case "ack":
				acking = false
				if r.err == nil {
					acked[r.key] = true
					refresh()
				} else {
					ackRetry[r.key] = now.Add(interval)
				}
			}
		}
		timer.Stop()
	}
}

// Only one process may advance a device's occurrence journal at a time.
func alarmOwner(dir string) (func(), error) {
	f, e := os.OpenFile(filepath.Join(dir, "alarms-owner.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("alarm scheduler is already running or cannot obtain its lock")
	}
	return func() { _ = f.Close() }, nil
}
func serve(ctx context.Context, c *client, args []string) error {
	f := flag.NewFlagSet("serve", flag.ContinueOnError)
	alarms := f.Bool("alarms", false, "enable local alarm playback")
	standaloneLighting := f.Bool("standalone-lighting", false, "apply staged lighting only while native Quasar is stopped")
	interval := f.Duration("interval", 10*time.Second, "heartbeat interval")
	if e := f.Parse(args); e != nil {
		return e
	}
	if *interval < 3*time.Second || *interval > 30*time.Second {
		return errors.New("interval must be 3–30 sec")
	}
	if e := os.MkdirAll(c.cfg.StateDir, 0700); e != nil {
		return e
	}
	ensureMuteGPIO()
	clock := newStationClock()
	go clock.run(ctx, c.cfg.StateDir)
	path := filepath.Join(c.cfg.StateDir, "alarms-cache.json")
	if *alarms {
		release, e := alarmOwner(c.cfg.StateDir)
		if e != nil {
			return e
		}
		defer release()
		// Only the exclusive scheduler owner can clear a crashed player's
		// markers, and it must do so before automatic wake capture starts.
		for _, name := range []string{"alarm-active", "alarm-command"} {
			if e := os.Remove(filepath.Join(c.cfg.StateDir, name)); e != nil && !os.IsNotExist(e) {
				return errors.New("cannot reset stale alarm state")
			}
		}
		child, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); scheduleAlarms(child, loadCache(path), *interval, c.alarmIO(path)) }()
		defer func() { stop(); <-done }()
	}
	go wakeLoop(ctx, c)
	go buttonLoop(ctx, c)
	jobsCtx, jobsStop := context.WithCancel(ctx)
	jobsDone := make(chan struct{})
	go func() {
		defer close(jobsDone)
		backoff := 5 * time.Second
		for jobsCtx.Err() == nil {
			if e := runJobs(jobsCtx, c); e == nil || jobsCtx.Err() != nil {
				return
			}
			logWarnf("device job runner unavailable; retrying safely")
			t := time.NewTimer(backoff)
			select {
			case <-jobsCtx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
		}
	}()
	defer func() { jobsStop(); <-jobsDone }()
	var spotifyPoll spotifyProfilePoll
	var lightingPoll lightingProfilePoll
	profileCtx, profileStop := context.WithCancel(ctx)
	defer func() { profileStop(); spotifyPoll.wg.Wait(); lightingPoll.wg.Wait() }()
	connected := false
	initialized := false
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for {
		child, cancel := context.WithTimeout(ctx, 5*time.Second)
		h, e := c.statusWithTelemetry(child)
		cancel()
		ok := e == nil
		if ok {
			applyLogLevel(c.cfg.LogLevel, h.LogLevel)
			clock.setZone(h.Timezone)
			syncClockFromServer(h.ServerTime)
		}
		spotifyPoll.heartbeat(profileCtx, c, time.Now(), ok)
		lightingPoll.heartbeat(profileCtx, c, time.Now(), ok, *standaloneLighting, h.Timezone)
		if ok != connected || !initialized {
			if ok {
				logInfof("station connected")
			} else {
				logWarnf("station offline; retrying")
			}
			initialized = true
			connected = ok
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
