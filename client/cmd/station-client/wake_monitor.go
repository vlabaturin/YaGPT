package main

import (
	"sync"
	"sync/atomic"
	"time"
)

// A cycle starts with a local or server listener and handles at most one
// question. Stopped, muted and failed states never retain a previous turn.
type voiceState string

const (
	voiceServer  voiceState = "server"
	voiceLocal   voiceState = "local_go"
	voiceVerify  voiceState = "recognizing"
	voiceListen  voiceState = "listening"
	voiceProcess voiceState = "processing"
	voiceSpeak   voiceState = "speaking"
	voiceCancel  voiceState = "cancelled"
)

func (s voiceState) allows(next voiceState) bool {
	if s == next {
		return true
	}
	switch next {
	case voiceServer, voiceLocal, "disabled", "native_owner", "mic_unavailable", "audio_busy", "model_error", "capture_error":
		return true
	case voiceVerify:
		return s == voiceServer || s == voiceLocal || s == voiceListen
	case voiceListen:
		return s == voiceServer || s == voiceLocal || s == voiceVerify
	case voiceProcess:
		return s == voiceServer || s == voiceLocal || s == voiceVerify || s == voiceListen
	case voiceSpeak:
		return s == voiceProcess || s == "" // an explicitly initiated turn has no wake phase
	case voiceCancel:
		return s == voiceListen || s == voiceVerify || s == voiceProcess || s == voiceSpeak
	}
	return false
}

// Fixed wire order: no question, filtered, recognizer error, local command,
// played, turn error, interrupted, first frames. No transcript or device ID.
// The eighth counter distinguishes consecutive turns with equal latency.
type wakeCounts [8]uint32
type wakeMonitor struct {
	enabled, stream, counters atomic.Bool
	mu                        sync.Mutex
	state                     voiceState
	source                    voiceState
	last                      string
	lastAt                    time.Time
	firstMS                   int64
	firstAt                   time.Time
	counts                    wakeCounts
}

func (m *wakeMonitor) transition(s voiceState) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.allows(s) {
		return false
	}
	m.state = s
	if s == voiceServer || s == voiceLocal {
		m.source = s
	}
	return true
}
func (m *wakeMonitor) listener(s string) { m.transition(voiceState(s)) }
func (m *wakeMonitor) idle() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.source != "" {
		m.state = m.source
	}
}

// Time to the first successful write to the player, not acoustic output.
func (m *wakeMonitor) firstFrame(ended time.Time) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.state.allows(voiceSpeak) || m.state == voiceSpeak {
		return
	}
	m.state = voiceSpeak
	if !ended.IsZero() && !now.Before(ended) && now.Sub(ended) < 2*time.Minute {
		m.firstAt = now
		m.firstMS = now.Sub(ended).Milliseconds()
		m.counts[7]++
	}
}
func (m *wakeMonitor) event(code string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range [...]string{"no_question", "filtered", "recognizer_failed", "command", "played", "turn_failed", "interrupted"} {
		if code == c {
			m.counts[i]++
			m.last, m.lastAt = code, time.Now()
			return
		}
	}
}
func (m *wakeMonitor) report(t *stationTelemetry, now time.Time) {
	if !m.enabled.Load() {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.WakeListener = string(m.state)
	if !now.Before(m.lastAt) && now.Sub(m.lastAt) < 5*time.Minute {
		t.WakeEvent = m.last
	}
	if m.counters.Load() {
		counts := m.counts
		t.WakeCounts = &counts
	} else if m.state == voiceVerify || m.state == voiceCancel {
		t.WakeListener = "processing"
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
	if !now.Before(m.firstAt) && now.Sub(m.firstAt) < 5*time.Minute {
		ms := m.firstMS
		t.WakeFirstPCM = &ms
	}
}
