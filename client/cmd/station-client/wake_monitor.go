package main

import (
	"sync/atomic"
	"time"
)

// The legacy Core rejects unknown telemetry keys. Wait for a capability
// acknowledgement before sending even the bounded, non-textual wake codes.
type wakeMonitor struct {
	enabled atomic.Bool
	stream  atomic.Bool
	latency atomic.Pointer[wakeTiming]
	state   atomic.Value // string
	last    atomic.Pointer[wakeEvent]
}

type wakeTiming struct {
	ms int64
	at time.Time
}

// Measured to the first successful write to the player, not acoustic output.
func (m *wakeMonitor) firstFrame(ended time.Time) {
	now := time.Now()
	m.listener("speaking")
	if !ended.IsZero() && !now.Before(ended) && now.Sub(ended) < 2*time.Minute {
		m.latency.Store(&wakeTiming{now.Sub(ended).Milliseconds(), now})
	}
}

type wakeEvent struct {
	code string
	at   time.Time
}

func (m *wakeMonitor) listener(state string) {
	if m.state.Load() != state {
		m.state.Store(state)
	}
}

func (m *wakeMonitor) event(code string) {
	m.last.Store(&wakeEvent{code, time.Now()})
}

func (m *wakeMonitor) report(t *stationTelemetry, now time.Time) {
	if !m.enabled.Load() {
		return
	}
	t.WakeListener, _ = m.state.Load().(string)
	if v := m.last.Load(); v != nil && now.Sub(v.at) >= 0 && now.Sub(v.at) < 5*time.Minute {
		t.WakeEvent = v.code
	}
	if !m.stream.Load() {
		if t.WakeListener == "speaking" {
			t.WakeListener = "processing"
		}
		if t.WakeEvent == "interrupted" {
			t.WakeEvent = "filtered"
		}
		return
	}
	if v := m.latency.Load(); v != nil && !now.Before(v.at) && now.Sub(v.at) < 5*time.Minute {
		ms := v.ms
		t.WakeFirstPCM = &ms
	}
}
