package main

import "testing"

func TestQuietOpeningLookAhead(t *testing.T) {
	var seg wakeSegment
	var p [wakeBlockOut]int16
	for _, peak := range []int16{400, 1500, -1201, 600} {
		seg.reset()
		p[1] = peak
		for range 30 {
			seg.add(p[:], true, false)
		}
		clear(p[:])
		for i := 1; i <= wakeSilence+12; i++ {
			_, done := seg.add(p[:], false, false)
			if done != (i >= wakeSilence) || seg.quietTail() != (peak > 0 && peak <= 1200 && i >= wakeSilence && i < wakeSilence+10) {
				t.Fatalf("peak=%d gap=%d", peak, i)
			}
		}
	}
}
