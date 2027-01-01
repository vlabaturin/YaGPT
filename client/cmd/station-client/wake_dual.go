package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"yagpt-client/internal/spotter"
)

func quasarRunning() bool {
	procs, e := os.ReadDir("/proc")
	if e != nil {
		return false
	}
	for _, p := range procs {
		if !p.IsDir() {
			continue
		}
		name := p.Name()
		if name == "" || name[0] < '0' || name[0] > '9' {
			continue
		}
		exe, e := os.Readlink(filepath.Join("/proc", name, "exe"))
		if e != nil {
			continue
		}
		if strings.HasPrefix(exe, "/system/vendor/quasar/") {
			return true
		}
	}
	return false
}

func currentRing(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "alarm-active"))
	return strings.TrimSpace(string(b))
}

func alarmActive(stateDir string) bool {
	_, e := os.Stat(filepath.Join(stateDir, "alarm-active"))
	return e == nil
}

// The standard daemon uses server VAD or the explicitly selected Go model.
func wakeLoop(parent context.Context, c *client) {
	wakeServerLoop(parent, c)
}

func wakeTurn(ctx context.Context, c *client, req wakeRequest, local *spotter.Detector) string {
	wav, kind := req.wav, req.kind
	ctx, release, e := c.focus.take(ctx, focusPriorityVoice)
	if e != nil {
		return "turn_failed"
	}
	defer release()
	unlock, e := audioLock(c.cfg.StateDir)
	if e != nil {
		return "turn_failed"
	}
	defer unlock()
	if !audioIdle() {
		return "turn_failed"
	}
	if ctx.Err() != nil || !micEnabled() || quasarRunning() || alarmActive(c.cfg.StateDir) {
		return "turn_failed"
	}
	// A single request also covers old servers returning a complete WAV.
	ctx, interrupt := context.WithCancelCause(ctx)
	defer interrupt(nil)
	start := time.Now()
	phase := startWakePhase(ctx, "THINKING")
	defer func() { phase.stop() }()
	output := c.speechOutput(func(volume int) {
		c.wake.firstFrame(req.ended)
		logDebugf("wake playback start: kind=%s first_pcm_ms=%d speech=%d gain_percent=%d", kind, time.Since(start).Milliseconds(), volume, speechGainPercent(volume))
		phase.stop()
		phase = startWakePhase(ctx, "SPEAKING")
	})
	stopGuard := c.interruptGuard(ctx, interrupt, &output, local)
	defer stopGuard()
	err := output.play(ctx, func(turn context.Context, sink speechSink) error {
		return c.receiveSpeech(turn, wav, true, "", kind, sink)
	})
	if errors.Is(context.Cause(ctx), errVoiceInterrupted) {
		return "interrupted"
	}
	if err != nil {
		if ctx.Err() == nil {
			logWarnf("wake turn failed: kind=%s err=%v", kind, err)
		}
		return "turn_failed"
	}
	logInfof("wake reply played: kind=%s ms=%d", kind, time.Since(start).Milliseconds())
	return "played"
}
