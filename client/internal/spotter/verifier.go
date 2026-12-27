package spotter

import (
	_ "embed"
	"encoding/binary"
	"math"
	"sync"
)

// Two small, fixed, int8 temporal CNNs. They verify the beginning of a
// candidate or an isolated control word; they do not replace the reference
// TFLite stream. The tensors are fixed training outputs checked into the
// repository, never microphone data; the runtime never retrains them.
//
//go:embed names.bin
var namesData string

//go:embed commands.bin
var commandsData string

const verifyFrames = 112

type verifyLayer struct {
	width, stride, inputs, outputs int
	weights, bias                  []float32
}
type verifier struct {
	conv []verifyLayer
	head layer
}

var namesNet = sync.OnceValue(func() *verifier { return unpackVerifier(namesData, 5) })
var commandsNet = sync.OnceValue(func() *verifier { return unpackVerifier(commandsData, 4) })

// Only called with the embedded, fixed-size exports. Expand once, on first
// use; server-only clients allocate no classifier workspaces or float weights.
func unpackVerifier(data string, n int) *verifier {
	floats := func(k int) []float32 {
		result := make([]float32, k)
		for j := range result {
			result[j] = math.Float32frombits(binary.LittleEndian.Uint32([]byte(data[:4])))
			data = data[4:]
		}
		return result
	}
	v := new(verifier)
	inputs := mels
	for _, shape := range [][3]int{{48, 5, 2}, {48, 5, 1}, {64, 5, 2}, {64, 5, 1}, {64, 3, 2}, {64, 3, 1}} {
		outputs, width, stride := shape[0], shape[1], shape[2]
		bias, scales := floats(outputs), floats(outputs)
		size := inputs * width
		weights := make([]float32, size*outputs)
		for i, k := range scales {
			for j := range size {
				weights[i*size+j] = float32(int8(data[i*size+j])) * k
			}
		}
		data = data[len(weights):]
		v.conv = append(v.conv, verifyLayer{width, stride, inputs, outputs, weights, bias})
		inputs = outputs
	}
	v.head.bias = floats(n)
	v.head.weights = floats(n * inputs)
	if len(data) != 0 {
		panic("incorrect embedded wake verifier layout")
	}
	return v
}

func (l *verifyLayer) apply(x, dst []float32, frames int) int {
	n := (frames + l.stride - 1) / l.stride
	span := l.width * l.inputs
	for i := range n {
		start := i*l.stride - l.width/2
		in := x[max(0, start)*l.inputs : min(frames, start+l.width)*l.inputs]
		off := max(0, -start) * l.inputs
		for j, sum := range l.bias {
			weights := l.weights[off : off+len(in)]
			for k, w := range weights {
				sum += in[k] * w
			}
			dst[i*l.outputs+j] = max(sum, 0)
			off += span
		}
	}
	return n
}

// All per-candidate buffers are bounded, local to the caller, and discarded
// between utterances. No feature or waveform history is shared by devices.
func (v *verifier) scores(input *[verifyFrames * mels]float32) [5]float32 {
	var a, b [verifyFrames / 2 * 64]float32
	x, y := input[:], a[:]
	frames := verifyFrames
	for i := range v.conv {
		frames = v.conv[i].apply(x, y, frames)
		x = y
		if i%2 == 0 {
			y = b[:]
		} else {
			y = a[:]
		}
	}
	var pooled [64]float32
	for i := range frames {
		for j := range pooled {
			pooled[j] += x[i*len(pooled)+j]
		}
	}
	for j := range pooled {
		pooled[j] /= float32(frames)
	}
	var p [5]float32
	v.head.apply(pooled[:], p[:], false)
	var total float32
	top := p[0]
	for i := range v.head.bias {
		top = max(top, p[i])
	}
	for i := range v.head.bias {
		p[i] = float32(math.Exp(float64(p[i] - top)))
		total += p[i]
	}
	for i := range v.head.bias {
		p[i] /= total
	}
	return p
}

// Window covers the onset, not the loudest word anywhere in a long phrase.
// Ignore the rest of the question. A late crop must not move unrelated
// speech into the name window.
type Window struct {
	input  [verifyFrames * mels]float32
	frames int
}

func (w *Window) Prepare(pcm []int16) bool {
	*w = Window{}
	var x [160][mels]float32
	var peaks [len(x)]float32
	high := float32(-100)
	frames := 0
	for ; len(pcm) >= frameSize && frames < len(x); pcm = pcm[hop:] {
		f := features((*[frameSize]int16)(pcm))
		copy(x[frames][:], f[:mels])
		peak := f[0]
		for _, power := range x[frames] {
			peak = max(peak, power)
		}
		peaks[frames] = peak
		high = max(high, peak)
		frames++
	}
	if high < 5 {
		return false
	}
	start, end := 0, frames
	for start < end && peaks[start] < high-8.3 {
		start++
	}
	for end > start && peaks[end-1] < high-8.3 {
		end--
	}
	if start > 52 || end-start < 12 {
		return false
	}
	w.frames = end - start
	start = max(0, start-3)
	end = min(frames, end+3, start+verifyFrames-3)
	for i := start; i < end; i++ {
		for j, p := range x[i] {
			w.input[(i-start+3)*mels+j] = max(0, (p-high+14)/5)
		}
	}
	return true
}

type Evidence struct {
	Kind   string
	Score  float32
	Joined float32
}

func (w *Window) Name() Evidence {
	if w.frames == 0 {
		return Evidence{}
	}
	p := namesNet().scores(&w.input)
	if p[1]+p[3] >= p[2]+p[4] {
		return Evidence{"gemini", p[1] + p[3], p[3]}
	}
	return Evidence{"gpt", p[2] + p[4], p[4]}
}
func (w *Window) Command() Evidence {
	if w.frames == 0 {
		return Evidence{}
	}
	p := commandsNet().scores(&w.input)
	k := 1
	for i := 2; i <= 3; i++ {
		if p[i] > p[k] {
			k = i
		}
	}
	return Evidence{Kind: labels[k+2], Score: p[k]}
}
