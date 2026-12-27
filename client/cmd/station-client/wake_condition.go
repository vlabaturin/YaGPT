package main

import (
	"encoding/binary"
	"math"
	"yagpt-client/internal/speechvad"
)

// Process only a bounded question after activation. Suppress microphone DC
// and low-frequency rumble with a 70 Hz high-pass. Use a single gain for
// the whole utterance (no pumping), up to 24 dB and with 6 dB headroom.
// The playback volume and all wake thresholds are independent of this gain.
func conditionQuestion(wav []byte) bool {
	b, rate := wavPCM16(wav)
	if rate != 16000 || len(b) < wakeBlockOut*2*10 || len(b)%2 != 0 {
		return false
	}
	var detector speechvad.Detector
	var frame [wakeBlockOut]int16
	var peak, previous, hp int
	active := 0
	for i := 0; i < len(b)/2; i++ {
		x := int(int16(binary.LittleEndian.Uint16(b[2*i:])))
		// Round toward zero so that a muted input decays fully.
		hp = x - previous + hp*973/1000
		previous = x
		peak = max(peak, hp, -hp)
		y := int16(max(-32768, min(32767, hp)))
		binary.LittleEndian.PutUint16(b[2*i:], uint16(y))
		frame[i%wakeBlockOut] = y
		if i%wakeBlockOut == wakeBlockOut-1 && detector.Active(frame, true) {
			active++
		}
	}
	if active < 6 || peak < 45 {
		return false
	}
	gain := math.Min(16, 16384/float64(peak))
	if gain <= 1 {
		return true
	}
	for i := 0; i < len(b); i += 2 {
		x := int16(binary.LittleEndian.Uint16(b[i:]))
		binary.LittleEndian.PutUint16(b[i:], uint16(int16(math.Round(float64(x)*gain))))
	}
	return true
}
