package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAlarmPreemptsOnlyOwnedVoice(t *testing.T) {
	var f audioFocus
	ctx, release, err := f.take(t.Context(), focusPriorityVoice)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err := f.take(t.Context(), focusPriorityVoice); !errors.Is(err, errPlayerBusy) {
		t.Fatal("double voice")
	}
	dir := t.TempDir()
	unlock, err := audioLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	go func() { <-ctx.Done(); unlock(); release() }()
	ring, drop, err := f.take(t.Context(), focusPriorityAlarm)
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	next, err := audioLock(dir)
	if err != nil {
		t.Fatal("alarm did not wait for voice shutdown", err)
	}
	defer next()
	if f.cancelVoice() || ring.Err() != nil {
		t.Error("voice cancellation killed alarm")
	}
	if _, _, err := f.take(t.Context(), focusPriorityVoice); !errors.Is(err, errPlayerBusy) {
		t.Fatal("voice replaced ringing alarm")
	}
	drop()
	_, done, err := f.take(t.Context(), focusPriorityVoice)
	if err != nil {
		t.Fatal(err)
	}
	done()
}

func TestAlarmLoopInterruptAndShutdown(t *testing.T) {
	for _, cmd := range []string{"stop", "snooze", "shutdown"} {
		t.Run(cmd, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "alarm-command")
			parent, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			want := error(nil)
			kind := "timer"
			if cmd == "snooze" {
				kind = "alarm"
				want = errAlarmSnoozed
			}
			if cmd == "shutdown" {
				want = context.Canceled
			}
			started := time.Now()
			err := playAlarmLoop(parent, path, kind, 30, func(ctx context.Context, pct int) error {
				if kind == "timer" && pct != 30 || kind == "alarm" && pct > 1 {
					t.Errorf("%s level %d", kind, pct)
				}
				if cmd == "shutdown" {
					stop()
				} else if e := os.WriteFile(path, []byte(cmd), 0600); e != nil {
					t.Fatal(e)
				}
				<-ctx.Done()
				return ctx.Err()
			})
			if !errors.Is(err, want) || time.Since(started) > 750*time.Millisecond {
				t.Fatalf("loop err=%v duration=%s", err, time.Since(started))
			}
		})
	}
}

func TestSnoozeJournalAndNewDeadline(t *testing.T) {
	old := testAlarm("morning", time.Now().Add(-time.Second))
	next := testAlarm("morning", time.Now().Add(5*time.Minute))
	syncCall := make(chan scheduledAlarm, 1)
	stored := make(chan scheduledAlarm, 4)
	played := make(chan scheduledAlarm, 4)
	var offline = true
	path := filepath.Join(t.TempDir(), "alarms-cache.json")
	io := alarmIO{now: time.Now, retry: time.Second,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) {
			if offline {
				return nil, errors.New("offline")
			}
			return []scheduledAlarm{next}, nil
		},
		save: func(c alarmCache) error {
			if e := saveCache(path, c); e != nil {
				return e
			}
			if len(c.Alarms) == 1 {
				stored <- c.Alarms[0]
			}
			return nil
		},
		play: func(ctx context.Context, a scheduledAlarm) error { played <- a; return errAlarmSnoozed },
		snooze: func(_ context.Context, a scheduledAlarm) (scheduledAlarm, error) {
			syncCall <- a
			if offline {
				return scheduledAlarm{}, errors.New("offline")
			}
			return next, nil
		}, ack: func(context.Context, scheduledAlarm) error { t.Error("ACK on snooze"); return nil }}
	stop := startAlarmTest(t, alarmCache{[]scheduledAlarm{old}}, time.Hour, io)
	waitAlarm(t, played)
	delayed := waitAlarm(t, stored)
	until, e := delayed.deadline()
	if e != nil || time.Until(until) < 299*time.Second || delayed.Played || delayed.key() != old.key() {
		t.Fatal(delayed)
	}
	if got := waitAlarm(t, syncCall); got != delayed {
		t.Fatal("sync before journal")
	}
	stop()
	offline = false
	restart := startAlarmTest(t, loadCache(path), time.Hour, io)
	if got := waitAlarm(t, stored); got.key() != next.key() || got.SnoozeUntil != "" {
		t.Fatal(got)
	}
	restart()
	if len(played) != 0 {
		t.Fatal("snoozed alarm replayed on restart")
	}
}

func TestCancelTimerUsesScopedCommand(t *testing.T) {
	a := testAlarm(strings.Repeat("a", 32), time.Now().Add(time.Hour))
	a.Kind = "timer"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text       string
			Execute    bool
			Occurrence scheduledAlarm
		}
		if r.Method != "POST" || r.URL.Path != "/device/v1/commands" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Occurrence.key() != a.key() || !body.Execute || body.Text != "отмени таймер "+a.ID {
			t.Error("unscoped timer cancellation")
		}
		json.NewEncoder(w).Encode(map[string]any{"executed": true, "intent": "timer_cancel"})
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL + "/device/v1"}
	if e := c.cancelTimer(t.Context(), a); e != nil {
		t.Fatal(e)
	}
}
