package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"mime"
	"net/http"
	"os/exec"
	"strconv"
	"time"
)

// v1: little-endian sizes + mono 16 kHz PCM16. A zero-length frame is
// the only success marker. Never re-send this request after an error.
const turnPCMMedia = "application/vnd.yagpt.pcm16-stream"
const turnPCMBlock = 64 << 10

var errVoiceFrames = errors.New("invalid or incomplete voice frames")

type speechSink func([]byte, int) error

func readVoiceFrames(ctx context.Context, r io.Reader, emit speechSink) error {
	var size [4]byte
	buf := make([]byte, turnPCMBlock)
	defer clear(buf)
	total := 0
	for count := 0; count <= 32768; count++ {
		if e := ctx.Err(); e != nil {
			return e
		}
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return errVoiceFrames
		}
		n := binary.LittleEndian.Uint32(size[:])
		if n == 0 {
			if total == 0 {
				return errVoiceFrames
			}
			return ctx.Err()
		}
		if n%2 != 0 || n > turnPCMBlock || total+int(n) > maxOutput || count == 32768 {
			return errVoiceFrames
		}
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return errVoiceFrames
		}
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := emit(buf[:n], 16000); e != nil {
			return e
		}
		total += int(n)
	}
	return errVoiceFrames
}

func (c *client) receiveSpeech(ctx context.Context, input []byte, execute bool, session, engine string, emit speechSink) error {
	path, err := turnPath(input, execute, session, engine)
	if err != nil {
		return err
	}
	res, err := c.openRequest(ctx, http.MethodPost, path, "audio/wav", turnPCMMedia, input)
	// Even a truncated response may have already changed the schedule.
	if execute {
		c.refreshAlarms()
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || res.StatusCode != http.StatusOK {
		return errVoiceFrames
	}
	switch typ {
	case turnPCMMedia:
		if res.Header.Get("X-YaGPT-Device-Operation") != "" || engine == "gpt" {
			return errVoiceFrames
		}
		// A later tool call can follow the first audio frame.
		if execute {
			defer c.refreshAlarms()
		}
		return readVoiceFrames(ctx, res.Body, emit)
	case "audio/wav":
		// One response, not a second request to an older server.
		b, err := bounded(res.Body, maxOutput)
		if err != nil {
			return err
		}
		defer clear(b)
		wave, err := c.resolveTurn(ctx, b, res.Header, execute)
		if err != nil {
			return err
		}
		defer clear(wave)
		data, hz := wavPCM16(wave)
		if len(data) == 0 || !validWAV(wave, false) {
			return errVoiceFrames
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return emit(data, int(hz))
	default:
		return errVoiceFrames
	}
}

type startSpeechPipe func(context.Context, int) (io.WriteCloser, func() error, error)

func startSpeechPCM(ctx context.Context, hz int) (io.WriteCloser, func() error, error) {
	if !audioIdle() {
		return nil, nil, errPlayerBusy
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/aplay", "-q", "-D", "default", "-t", "raw", "-f", "S16_LE", "-r", strconv.Itoa(hz), "-c", "1", "-B", "120000", "-F", "20000")
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		_ = pipe.Close()
		return nil, nil, err
	}
	return pipe, cmd.Wait, nil
}

// One process per reply. The network reader borrows bounded PCM slices;
// the pipe provides backpressure instead of a growing playback queue.
type speechPlayback struct {
	start     startSpeechPipe
	allowed   func() bool
	first     func(int)
	reference func([]byte, int)
	volume    func() int
}

func (p speechPlayback) play(parent context.Context, receive func(context.Context, speechSink) error) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	firstTimeout := time.AfterFunc(24*time.Second, cancel)
	defer firstTimeout.Stop()
	var pipe io.WriteCloser
	var wait func() error
	var rate, gain, volume int
	started := false
	err := receive(ctx, func(b []byte, hz int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(b) == 0 || len(b)%2 != 0 || hz < 8000 || hz > 48000 {
			return errVoiceFrames
		}
		if !p.allowed() {
			return context.Canceled
		}
		if pipe == nil {
			if !firstTimeout.Stop() {
				return context.DeadlineExceeded
			}
			volume = p.volume()
			gain = speechGainBP(volume)
			rate = hz
			w, done, e := p.start(ctx, hz)
			if e != nil {
				return e
			}
			pipe, wait = w, done
		} else if hz != rate {
			return errVoiceFrames
		}
		attenuatePCM16(b, gain)
		// Keep reference data close to playout, even for an old full WAV.
		for len(b) > 0 {
			n := min(len(b), hz/50*2)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if p.reference != nil {
				p.reference(b[:n], hz)
			}
			written, e := pipe.Write(b[:n])
			if e != nil {
				return e
			}
			if written != n {
				return io.ErrShortWrite
			}
			if !started && p.first != nil {
				p.first(volume)
				started = true
			}
			b = b[n:]
		}
		return nil
	})
	if err == nil {
		err = ctx.Err()
	}
	if pipe == nil && err == nil {
		return errVoiceFrames
	}
	if pipe != nil {
		if err != nil {
			cancel()
		}
		closeErr := pipe.Close()
		waitErr := wait()
		if err == nil {
			err = errors.Join(ctx.Err(), closeErr, waitErr)
		}
	}
	return err
}

func (c *client) speechOutput(first func(int)) speechPlayback {
	return speechPlayback{start: startSpeechPCM, first: first, volume: func() int { return categoryVolume(c.cfg.StateDir, "speech") }, allowed: func() bool { return micEnabled() && !alarmActive(c.cfg.StateDir) }}
}
