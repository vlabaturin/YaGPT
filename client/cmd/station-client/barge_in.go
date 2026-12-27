package main

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"yagpt-client/internal/speechvad"
	"yagpt-client/internal/spotter"
)

var errVoiceInterrupted = errors.New("voice interrupted")

func (c config) interruptible() bool {
	return c.LocalBargeIn && !c.DisableWake && c.LocalWakeModel != ""
}

// A local interruption has no route to a provider, the alarm queue or
// a subsequent question. Require an isolated command, not part of a phrase.
func confirmedStop(net *spotter.Detector, samples []int16) bool {
	if net == nil {
		return false
	}
	net.Reset()
	defer net.Reset()
	net.Push(samples)
	hit := net.Result()
	if hit.Kind != "stop" {
		return false
	}
	var w spotter.Window
	if !w.Prepare(samples) {
		return false
	}
	cmd := w.Command()
	return cmd.Kind == "stop" && cmd.Score >= .55
}

func listenForStop(ctx context.Context, raw io.Reader, ref *echoReference, net *spotter.Detector, allowed func() bool) bool {
	var mixer wakeMixer
	var vad speechvad.Detector
	var seg wakeSegment
	defer seg.reset()
	defer clear(mixer.in[:])
	dropping := false
	for ctx.Err() == nil {
		f, err := mixer.read(raw)
		if err != nil || ctx.Err() != nil || !allowed() || !ref.suppress(&f.pcm) {
			return false
		}
		speech := vad.Active(f.pcm, f.speech)
		if dropping {
			if speech {
				seg.quiet = 0
			} else {
				seg.quiet++
			}
			if seg.quiet >= wakeSilence {
				dropping = false
				seg.reset()
			}
			continue
		}
		seg.add(f.pcm[:], speech, false)
		if len(seg.pcm)/wakeBlockOut-seg.count-seg.quiet > 130 {
			dropping = true
			seg.reset()
			continue
		}
		if seg.quiet < 16 {
			continue
		}
		if seg.voiced >= 7 && confirmedStop(net, seg.pcm) {
			return ctx.Err() == nil && allowed()
		}
		seg.reset()
	}
	return false
}

func wakeRecorder(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "/usr/bin/arecord", "-q", "-D", "default", "-t", "raw", "-f", "S16_LE", "-r", "48000", "-c", "6")
}

// Start only after the main reader has closed ALSA. The parent muteGuard
// also revokes access during provider I/O or a blocked arecord read.
func (c *client) interruptGuard(ctx context.Context, interrupt context.CancelCauseFunc, output *speechPlayback, net *spotter.Detector) func() {
	if !c.cfg.interruptible() || net == nil || ctx.Err() != nil || !micEnabled() || alarmActive(c.cfg.StateDir) || quasarRunning() {
		return func() {}
	}
	recCtx, stop := context.WithCancel(ctx)
	rec := wakeRecorder(recCtx)
	raw, err := rec.StdoutPipe()
	if err != nil || rec.Start() != nil {
		stop()
		logWarnf("local voice interruption unavailable")
		return func() {}
	}
	ref := new(echoReference)
	output.reference = ref.write
	done := make(chan struct{})
	go func() {
		defer close(done)
		if listenForStop(recCtx, raw, ref, net, func() bool { return !alarmActive(c.cfg.StateDir) }) && micEnabled() && !quasarRunning() {
			interrupt(errVoiceInterrupted)
		}
		stop()
		_ = raw.Close()
		_ = rec.Wait()
	}()
	return func() { stop(); <-done; ref.clear() }
}
