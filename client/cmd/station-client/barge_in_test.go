package main

import (
	"context"
	"testing"
	"time"

	"yagpt-client/internal/spotter"
)

func TestLocalInterruptNeedsOptIn(t *testing.T) {
	for _, c := range []config{{}, {DisableWake: true, LocalWakeModel: "/model", LocalBargeIn: true}, {LocalWakeModel: "/model"}, {LocalBargeIn: true}} {
		if c.interruptible() {
			t.Errorf("unexpected local audio capture")
		}
	}
	if !(config{LocalBargeIn: true, LocalWakeModel: "/model"}).interruptible() {
		t.Fatal("missing local opt-in")
	}
}
func TestLocalStopRejectsNoiseAndMute(t *testing.T) {
	net, err := spotter.Load("../../../core/scripts/wake-custom/model.tflite")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		ctx, cancel := context.WithCancel(t.Context())
		if i == 0 {
			cancel()
		}
		buf := wakePDMFixture(-35, 80, -30)
		if listenForStop(ctx, buf, new(echoReference), net, func() bool { return i != 1 }) {
			t.Error("noise triggered stop")
		}
		cancel()
	}
}
func TestFirstFrameRequiresCapability(t *testing.T) {
	var w wakeMonitor
	w.enabled.Store(true)
	w.firstFrame(time.Now().Add(-500 * time.Millisecond))
	w.event("interrupted")
	var legacy, now, expired stationTelemetry
	w.report(&legacy, time.Now())
	if legacy.WakeEvent != "filtered" || legacy.WakeListener != "processing" || legacy.WakeFirstPCM != nil {
		t.Fatal("legacy heartbeat incompatible")
	}
	w.stream.Store(true)
	w.report(&now, time.Now())
	if now.WakeFirstPCM == nil || *now.WakeFirstPCM < 500 || now.WakeListener != "speaking" || now.WakeEvent != "interrupted" {
		t.Fatal("missing wake timing")
	}
	w.report(&expired, time.Now().Add(6*time.Minute))
	if expired.WakeFirstPCM != nil || expired.WakeEvent != "" {
		t.Fatal("stale timing")
	}
}
