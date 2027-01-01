package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"time"
)

// v1: little-endian uint32 byte count, then mono s16le at 16 kHz. A
// successful stream ends with length zero. EOF alone means playback failed.
const devicePCMType = "application/vnd.yagpt.pcm16-stream"
const devicePCMBlock = 64 << 10

func (s *core) streamGemini(ctx context.Context, engine string) *geminiVoice {
	if engine != "gemini" && engine != "" {
		return nil
	}
	switch v := s.voice.(type) {
	case *voiceRouter:
		if engine == "gemini" {
			return newGeminiVoice()
		}
		g, _ := v.pick(ctx).(*geminiVoice)
		return g
	case *geminiVoice:
		return v
	}
	return nil
}

// Three 24 kHz samples yield exactly two 16 kHz samples. Carry fractions
// across provider messages so splitting the waveform cannot introduce clicks.
type geminiResampler struct {
	rest []byte
	emit func([]byte) error
}

func (s *geminiResampler) write(frame []byte) error {
	if len(s.rest) > 0 {
		n := min(6-len(s.rest), len(frame))
		s.rest = append(s.rest, frame[:n]...)
		frame = frame[n:]
		if len(s.rest) == 6 {
			if err := s.emit(resamplePCM16(s.rest, 24000, bridgeRate)); err != nil {
				return err
			}
			s.rest = s.rest[:0]
		}
	}
	for len(frame) >= 6 {
		n := min(len(frame)/6, devicePCMBlock/4) * 6
		out := resamplePCM16(frame[:n], 24000, bridgeRate)
		err := s.emit(out)
		clear(out)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	s.rest = append(s.rest, frame...)
	return nil
}
func (s *geminiResampler) finish() error {
	defer clear(s.rest)
	if len(s.rest) == 4 {
		return s.emit(resamplePCM16(s.rest, 24000, bridgeRate))
	}
	return nil
}

func (d *deviceGateway) firstAudio(start time.Time) {
	elapsed := uint64(time.Since(start).Milliseconds())
	d.history.firstAudio(elapsed)
	d.turnFirstMS.Store(elapsed)
	d.turnStreamed.Add(1)
	logDebugf("turn: first audio ms=%d", elapsed)
}

// Use content negotiation on the existing authenticated turn. execute is
// validated independently of Accept. Older servers return a WAV in the
// very same request, without a second POST or a replay of a tool.
func (d *deviceGateway) pcmTurn(ctx context.Context, w http.ResponseWriter, g *geminiVoice, wav []byte, tool voiceToolFunc, start time.Time) bool {
	started := false
	controller := http.NewResponseController(w)
	write := func(p []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(p) > devicePCMBlock || len(p)%2 != 0 {
			return errGeminiAudio
		}
		if !started {
			w.Header().Set("Content-Type", devicePCMType)
			w.Header().Set("X-Accel-Buffering", "no")
			w.Header().Set("X-YaGPT-Provider", "gemini_live")
			w.Header().Set("X-YaGPT-Intent", "chat")
		}
		var size [4]byte
		binary.LittleEndian.PutUint32(size[:], uint32(len(p)))
		first := !started
		started = true // headers may already be committed even on a short write
		if n, e := w.Write(size[:]); e != nil {
			return e
		} else if n != len(size) {
			return io.ErrShortWrite
		}
		if len(p) > 0 {
			if n, e := w.Write(p); e != nil {
				return e
			} else if n != len(p) {
				return io.ErrShortWrite
			}
		}
		if err := controller.Flush(); err != nil {
			return err
		}
		if first {
			d.firstAudio(start)
		}
		return nil
	}
	rs := geminiResampler{emit: write}
	voice := *g
	if preconnectEnabled() {
		voice.warm = &d.warm
	}
	_, err := voice.exchange(ctx, wav, tool, rs.write)
	if err == nil {
		err = rs.finish()
	}
	if !started {
		if ctx.Err() != nil {
			fail(w, 408, "turn_cancelled", "Turn cancelled")
		} else {
			if err == nil {
				err = errRealtimeNoAudio
			}
			voiceFailure(w, err)
		}
		return false
	}
	// No JSON or success sentinel after a partial response.
	return err == nil && write(nil) == nil
}

// Retain the preview contract (16 self-contained WAVs, each <= 2 MiB).
// Reserve the last three slots for large replies; short replies stream
// immediately. The minimum valid WAV payload on older clients is 3200 B.
type previewStream struct {
	pcm    []byte
	chunks int
	send   func(string, any) error
}

func (p *previewStream) emit(frame []byte) error {
	p.pcm = append(p.pcm, frame...)
	for {
		n := 3200
		if p.chunks > 0 {
			n = 8000
		}
		if p.chunks >= 13 {
			n = (2 << 20) - 44
		}
		if len(p.pcm) < n {
			return nil
		}
		if err := p.flush(n); err != nil {
			return err
		}
	}
}
func (p *previewStream) flush(n int) error {
	if p.chunks >= 16 {
		return errors.New("SSE voice chunk limit")
	}
	b := encodePCMWAV(p.pcm[:n], bridgeRate)
	defer clear(b)
	if err := p.send("audio", map[string]any{"index": p.chunks, "wav": b}); err != nil {
		return err
	}
	p.chunks++
	clear(p.pcm[:n])
	p.pcm = p.pcm[n:]
	return nil
}
func (p *previewStream) finish() error {
	if len(p.pcm) == 0 {
		return nil
	}
	if len(p.pcm) < 3200 {
		p.pcm = append(p.pcm, make([]byte, 3200-len(p.pcm))...)
	}
	return p.flush(len(p.pcm))
}
