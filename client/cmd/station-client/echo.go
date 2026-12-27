package main

import (
	"encoding/binary"
	"sync"
)

// Echo suppression for local interruption only. The reference is the exact
// post-volume waveform written to aplay, including pipe/ALSA read-ahead.
// It must never enter a request, a log, or a later microphone session.
const echoHistory = 16000

type echoReference struct {
	mu        sync.Mutex
	history   [2 * echoHistory]int16 // mirror for contiguous lag windows
	end, next int64
	scans     int
	disabled  bool
}

func (r *echoReference) write(p []byte, hz int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if hz != 16000 || len(p)%2 != 0 {
		r.disabled = true // unknown reference: fail closed for interruptions
		return
	}
	for i := 0; i < len(p); i += 2 {
		pos := int(r.end % echoHistory)
		x := int16(binary.LittleEndian.Uint16(p[i:]))
		r.history[pos], r.history[pos+echoHistory] = x, x
		r.end++
	}
}

func (r *echoReference) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.history[:])
	r.disabled = true
}

// Squared normalized correlation, plus the signed least-squares gain.
// Skip the full delay search while alignment is stable.
func correlate(p, ref []int16, step int) (score, gain float64) {
	var dot, source, mic int64
	for i := 0; i < len(p); i += step {
		a, b := int64(p[i]), int64(ref[i])
		dot += a * b
		source += b * b
		mic += a * a
	}
	if source == 0 || mic == 0 {
		return 0, 0
	}
	gain = float64(dot) / float64(source)
	return gain * float64(dot) / float64(mic), gain
}

func (r *echoReference) suppress(p *[wakeBlockOut]int16) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.disabled {
		return false
	}
	if r.end < wakeBlockOut {
		return true
	}
	first, last := max(0, r.end-echoHistory), r.end-wakeBlockOut
	window := func(offset int64) []int16 { pos := offset % echoHistory; return r.history[pos : pos+wakeBlockOut] }
	best := r.next
	var score, gain float64
	if best >= first && best <= last {
		score, gain = correlate(p[:], window(best), 1)
	}
	r.scans--
	if score < .35 && r.scans <= 0 {
		// Sparse coarse search at most once per 50 ms, then verify every
		// sample before subtracting. A false coarse match is not a veto.
		r.scans = 5
		var quality float64
		lag := first
		for j := first; j <= last; j++ {
			if q, _ := correlate(p[:], window(j), 8); q > quality {
				lag, quality = j, q
			}
		}
		if q, a := correlate(p[:], window(lag), 1); q > score {
			best, score, gain = lag, q, a
		}
	}
	r.next = best + wakeBlockOut
	if score < .35 || gain > 24 || gain < -24 {
		return true
	}
	if score > .975 {
		clear(p[:])
		return true
	}
	// A user talking over the reply leaves a residual. Do not blanket-mute
	// the frame: keep uncorrelated near-end speech for the stop detector.
	ref := window(best)
	for i, x := range p {
		p[i] = int16(max(-32768, min(32767, int(x)-int(gain*float64(ref[i])))))
	}
	return true
}
