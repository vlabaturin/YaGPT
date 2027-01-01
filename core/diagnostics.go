package main

import (
	"sync"
	"time"
)

// A bounded rolling window of numeric data, not a second event/device log.
// Samples are taken on heartbeat, never on a dashboard refresh.
const diagnosticSamples = 60

type heartbeatSample struct {
	At    time.Time `json:"at"`
	Load  *uint64   `json:"load1_milli,omitempty"`
	RTT   *int64    `json:"rtt_ms,omitempty"`
	RSS   *uint64   `json:"rss_kib,omitempty"`
	First *int64    `json:"first_pcm_ms,omitempty"`
}
type diagnosticHistory struct {
	mu         sync.Mutex
	heartbeats []heartbeatSample
	first      []uint64
}

func appendSample[T any](series []T, s T) []T {
	if len(series) == diagnosticSamples {
		copy(series, series[1:])
		series = series[:diagnosticSamples-1]
	}
	return append(series, s)
}

func (s *telemetryStore) observeTelemetry(t *deviceTelemetry) {
	h := &s.history
	h.mu.Lock()
	defer h.mu.Unlock()
	t.LastChecked = time.Now().UTC()
	sample := heartbeatSample{At: t.LastChecked, Load: t.Load1Milli, RTT: t.RTTMS, RSS: t.RSS}
	// First PCM is included in several heartbeats. Only count a new sample
	// when the client reports a different first frame, even for equal times.
	prev := s.latest()
	if t.WakeCounts != nil && t.WakeFirstPCM != nil && (prev == nil || prev.WakeCounts == nil || prev.WakeCounts[7] != t.WakeCounts[7] ||
		(prev.Uptime != nil && t.Uptime != nil && *prev.Uptime > *t.Uptime)) {
		sample.First = t.WakeFirstPCM
	}
	h.heartbeats = appendSample(h.heartbeats, sample)
	s.sample.Store(t)
}
func (h *diagnosticHistory) firstAudio(ms uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.first = appendSample(h.first, ms)
}

type diagnosticReport struct {
	Samples   []heartbeatSample `json:"samples"`
	CoreFirst []uint64          `json:"core_first_ms"`
	Wake      map[string]uint32 `json:"wake,omitempty"`
	Events    map[string]uint64 `json:"events"`
	Requests  []requestSample   `json:"requests"`
}
type requestSample struct {
	Type     string `json:"type"`
	Status   string `json:"status"`
	Duration int64  `json:"ms"`
}

func (s *core) diagnostics() diagnosticReport {
	page := s.events.page(0, eventCapacity)
	r := diagnosticReport{Samples: []heartbeatSample{}, CoreFirst: []uint64{}, Events: page.Stats, Requests: []requestSample{}}
	for _, v := range page.Items {
		if v.Kind == "model" || v.Kind == "turn" {
			r.Requests = appendSample(r.Requests, requestSample{Type: v.Kind, Status: v.Status, Duration: v.DurationMS})
		}
	}
	if d := s.device; d != nil {
		h := &d.history
		h.mu.Lock()
		defer h.mu.Unlock()
		r.Samples = append(r.Samples, h.heartbeats...)
		r.CoreFirst = append(r.CoreFirst, h.first...)
		if t := d.latest(); t != nil && t.WakeCounts != nil {
			r.Wake = make(map[string]uint32)
			for i, name := range [...]string{"no_question", "filtered", "recognizer_failed", "command", "played", "turn_failed", "interrupted", "first_frames"} {
				r.Wake[name] = t.WakeCounts[i]
			}
		}
	}
	return r
}
