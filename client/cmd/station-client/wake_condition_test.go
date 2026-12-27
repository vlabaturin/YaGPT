package main

import (
	"encoding/binary"
	"math"
	"math/rand"
	"testing"

	"yagpt-client/internal/speechvad"
)

func TestLocalAdaptiveAndInputGain(t *testing.T) {
	for _, name := range []string{"silent", "dc", "hum", "click", "hiss", "quiet", "loud"} {
		t.Run(name, func(t *testing.T) {
			var vad speechvad.Detector
			var pcm []int16
			activity := 0
			rng := rand.New(rand.NewSource(2))
			peak := 0
			for i := 0; i < 140; i++ {
				var p [wakeBlockOut]int16
				for j := range p {
					n := float64(i*len(p) + j)
					var x float64
					switch name {
					case "dc":
						x = 1520
					case "click":
						if i == 49 && j == 36 {
							x = 26000
						}
					case "hum":
						x = 300 * math.Sin(2*math.Pi*n*50/16000)
					case "hiss":
						x = 40 * rng.NormFloat64()
					case "quiet", "loud":
						a := 50.
						if name == "loud" {
							a = 13200
						}
						if i >= 25 && i < 115 {
							x = a * (1 + .75*math.Sin(n*2*math.Pi/2160)) * math.Sin(n*2*math.Pi*260/16000)
						}
					}
					p[j] = int16(x)
					peak = max(peak, int(p[j]), -int(p[j]))
				}
				if vad.Active(p, name == "loud" || name == "hum" || name == "dc") {
					activity++
				}
				pcm = append(pcm, p[:]...)
			}
			wav := wavFromPCM16k(pcm)
			voice := name == "quiet" || name == "loud"
			if conditionQuestion(wav) != voice || (activity >= 12) != voice {
				t.Fatalf("voiced=%t frames=%d", voice, activity)
			}
			out, rate := wavPCM16(wav)
			if rate != 16000 || len(out) != len(pcm)*2 {
				t.Fatal("changed WAV header")
			}
			var after int
			for i := 0; i < len(out); i += 2 {
				x := int(int16(binary.LittleEndian.Uint16(out[i:])))
				after = max(after, x, -x)
			}
			if (name == "quiet" && (after < 500 || after > peak*17)) || (name == "loud" && after > peak*11/10) {
				t.Fatalf("peak %d -> %d", peak, after)
			}
		})
	}
}
