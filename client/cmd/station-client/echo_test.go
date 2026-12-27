package main

import (
	"encoding/binary"
	"math/rand"
	"sync"
	"testing"
)

func TestDelayedEchoAndDoubleTalk(t *testing.T) {
	rng := rand.New(rand.NewSource(178))
	var e echoReference
	defer e.clear()
	// 1.7 seconds wraps the one-second history. Delays need not be multiples of a frame.
	src := make([]int16, 27000)
	b := make([]byte, len(src)*2)
	for i := range src {
		src[i] = int16((rng.Intn(2400) - 1200) * 4)
		binary.LittleEndian.PutUint16(b[i*2:], uint16(src[i]))
	}
	e.write(b, 16000)
	for k := range 5 {
		var mic, near [wakeBlockOut]int16
		for i := range mic {
			if k >= 2 {
				near[i] = int16(rng.Intn(1300) - 650)
			}
			mic[i] = src[17127+k*wakeBlockOut+i]/2 + near[i]
		}
		if !e.suppress(&mic) {
			t.Fatal("lost reference")
		}
		var err, pow int64
		for i, x := range mic {
			d := int64(x) - int64(near[i])
			err += d * d
			pow += int64(near[i]) * int64(near[i])
		}
		if err > pow/12 {
			t.Fatalf("frame %d: echo or near-end lost: %d / %d", k, err, pow)
		}
	}
	var voice [wakeBlockOut]int16
	for i := range voice {
		voice[i] = int16(rng.Intn(640) - 320)
	}
	before := voice
	if !e.suppress(&voice) || before != voice {
		t.Fatal("removed unrelated speech")
	}
	e.write(b[:10], 24000)
	if e.suppress(&voice) {
		t.Fatal("allowed unsupported reference")
	}
}
func TestEchoReferenceConcurrentAndClear(t *testing.T) {
	var e echoReference
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 30 {
			e.write([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, 16000)
		}
	})
	wg.Go(func() {
		for range 30 {
			var p [wakeBlockOut]int16
			e.suppress(&p)
		}
	})
	wg.Wait()
	e.clear()
	if e.history != [2 * echoHistory]int16{} {
		t.Error("did not clear reference")
	}
}
