package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestVoiceCycleAndCounterPrivacy(t *testing.T) {
	var w wakeMonitor
	w.enabled.Store(true)
	w.stream.Store(true)
	if !w.transition(voiceLocal) || w.transition(voiceSpeak) || w.transition("unknown") {
		t.Fatal("invalid idle transition")
	}
	for _, next := range []voiceState{voiceListen, voiceVerify, voiceListen, voiceProcess} {
		if !w.transition(next) {
			t.Fatal(next)
		}
	}
	w.firstFrame(time.Now().Add(-75 * time.Millisecond))
	w.firstFrame(time.Now())
	if w.transition(voiceVerify) || !w.transition(voiceCancel) {
		t.Fatal("invalid reply transition")
	}
	w.event("interrupted")
	w.event("arbitrary")
	var old, cur stationTelemetry
	w.report(&old, time.Now())
	if old.WakeListener != "processing" || old.WakeCounts != nil {
		t.Fatal("legacy leaked new fields")
	}
	w.counters.Store(true)
	w.idle()
	w.report(&cur, time.Now())
	if cur.WakeListener != "local_go" || cur.WakeEvent != "interrupted" || cur.WakeCounts == nil || *cur.WakeCounts != (wakeCounts{0, 0, 0, 0, 0, 0, 1, 1}) || cur.WakeFirstPCM == nil || *cur.WakeFirstPCM < 75 {
		t.Fatalf("invalid counters: %+v", cur)
	}
	w.event("interrupted")
	if cur.WakeCounts[6] != 1 {
		t.Fatal("report is mutable")
	}
}

func TestWakeCounterPayloadBound(t *testing.T) {
	large := uint64(1 << 34)
	n := int64(119999)
	yes := true
	t0 := stationTelemetry{Version: "999.999.999", WakeListener: "mic_unavailable", WakeEvent: "recognizer_failed", WakeMode: "dialog", WakeResult: "display_unavailable", WakeElapsed: &n, WakeFirstPCM: &n, WakeCounts: new(wakeCounts), LightingState: "standalone_applied", LightingDigest: strings.Repeat("a", 64), Uptime: &large, RSS: &large, Available: &large, Muted: &yes, Capture: &yes, Busy: &yes, JobsReady: &yes, DialogReady: &yes, ExplicitReady: &yes}
	for i := range t0.WakeCounts {
		t0.WakeCounts[i] = ^uint32(0)
	}
	t0.stationExtraMetrics = stationExtraMetrics{ProcessTicks: &large, Load1Milli: &large, RTTMS: &n, OffsetMS: &n, VolumePct: &large}
	raw, err := json.Marshal(t0)
	if err != nil || len(raw) > 1024 {
		t.Fatalf("size=%d err=%v", len(raw), err)
	}
}
