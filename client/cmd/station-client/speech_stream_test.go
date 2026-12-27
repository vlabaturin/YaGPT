package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testPCMOutput struct {
	bytes.Buffer
	closed bool
}

func (b *testPCMOutput) Close() error { b.closed = true; return nil }
func framedSpeech(samples ...[]byte) []byte {
	var b bytes.Buffer
	for _, p := range samples {
		_ = binary.Write(&b, binary.LittleEndian, uint32(len(p)))
		b.Write(p)
	}
	return b.Bytes()
}
func TestSpeechFrameBoundaries(t *testing.T) {
	b := []byte{1, 2, 3, 4}
	for _, tc := range []struct {
		name string
		wire []byte
		want int
		ok   bool
	}{
		{"complete", framedSpeech(b, b, nil), 2, true},
		{"empty", nil, 0, false},
		{"no audio", framedSpeech(nil), 0, false},
		{"partial", framedSpeech(b), 1, false},
		{"odd", framedSpeech([]byte{1}, nil), 0, false},
		{"oversize", framedSpeech(make([]byte, turnPCMBlock+2)), 0, false},
		{"truncated", framedSpeech(b)[:6], 0, false},
		{"missing header", []byte{255, 0, 1}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			count := 0
			err := readVoiceFrames(t.Context(), bytes.NewReader(tc.wire), func(p []byte, rate int) error {
				if !bytes.Equal(b, p) || rate != 16000 {
					t.Error("wrong PCM")
				}
				count++
				return nil
			})
			if count != tc.want || (err == nil) != tc.ok {
				t.Fatal(count, err)
			}
		})
	}
}
func TestWakeSinglePostStreamingAndLegacy(t *testing.T) {
	for _, mode := range []string{"pcm", "legacy", "interrupted", "action", "wrong media"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			var starts, waits int
			out := &testPCMOutput{}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("X-Device-ID") != "station" || r.Header.Get("Accept") != turnPCMMedia || r.URL.Path != "/device/v1/turn" || r.URL.Query().Get("execute") != "true" || r.URL.Query().Get("engine") != "gemini" {
					t.Error("missing turn options")
				}
				if mode == "legacy" {
					b := make([]int16, 1600)
					for i := range b {
						b[i] = 10000
					}
					w.Header().Set("Content-Type", "audio/wav")
					w.Write(wavFromPCM16k(b))
					return
				}
				if mode == "action" {
					w.Header().Set("X-YaGPT-Device-Operation", "playback_stop")
				}
				if mode == "wrong media" {
					w.Header().Set("Content-Type", "text/plain")
				} else {
					w.Header().Set("Content-Type", turnPCMMedia)
				}
				samples := bytes.Repeat([]byte{16, 39}, 800)
				w.Write(framedSpeech(samples, samples))
				if mode != "interrupted" {
					w.Write(framedSpeech(nil))
				}
			}))
			defer srv.Close()
			c := &client{cfg: config{ID: "station", Token: "test"}, base: srv.URL + "/device/v1", http: srv.Client()}
			player := speechPlayback{allowed: func() bool { return true }, volume: func() int { return 3 }, start: func(ctx context.Context, hz int) (io.WriteCloser, func() error, error) {
				starts++
				if hz != 16000 {
					t.Error("wrong sample rate")
				}
				return out, func() error {
					waits++
					if !out.closed {
						t.Error("wait before closing pipe")
					}
					if mode == "interrupted" && ctx.Err() == nil {
						t.Error("unaborted player")
					}
					return nil
				}, nil
			}}
			err := player.play(t.Context(), func(ctx context.Context, emit speechSink) error {
				return c.receiveSpeech(ctx, alarmWAV(), true, "", "gemini", emit)
			})
			if (err == nil) != (mode == "pcm" || mode == "legacy") || calls.Load() != 1 {
				t.Fatal(calls.Load(), err)
			}
			if mode == "action" || mode == "wrong media" {
				if starts != 0 {
					t.Fatal("played invalid reply")
				}
				return
			}
			if !bytes.Equal(out.Bytes(), bytes.Repeat([]byte{9, 0}, 1600)) || starts != 1 || waits != 1 {
				t.Fatal(out.Len(), starts, waits)
			}
		})
	}
}
func TestSpeechCancelDuringBlockedPlayer(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stopped atomic.Bool
	player := speechPlayback{allowed: func() bool { return true }, volume: func() int { return 100 }, start: func(ctx context.Context, hz int) (io.WriteCloser, func() error, error) {
		reader, writer := io.Pipe()
		go func() { <-ctx.Done(); reader.CloseWithError(context.Canceled) }()
		return writer, func() error { stopped.Store(true); return nil }, nil
	}}
	done := make(chan error, 1)
	started := make(chan struct{})
	go func() {
		done <- player.play(ctx, func(ctx context.Context, emit speechSink) error {
			return readVoiceFrames(ctx, strings.NewReader(string(framedSpeech([]byte{1, 2}, nil))), func(b []byte, rate int) error { close(started); return emit(b, rate) })
		})
	}()
	<-started
	// Exercise an actual blocked pipe rather than speaker hardware.
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !stopped.Load() {
			t.Fatal(stopped.Load(), err)
		}
	case <-time.After(time.Second):
		t.Fatal("uncancellable aplay")
	}
}
