package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Gemini sends a binary setup reply and arbitrary PCM boundaries. Waiting
// for the HTTP client to release the second frame proves real backpressure
// and catches implementations that flush only after turnComplete.
func localGeminiStream(t *testing.T, reply func(context.Context, *websocket.Conn, bool)) (*deviceGateway, *httptest.Server, *atomic.Int32) {
	t.Helper()
	var connections atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sock, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer sock.CloseNow()
		connections.Add(1)
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		var tools bool
		for {
			_, b, err := sock.Read(ctx)
			if err != nil {
				return
			}
			var f struct {
				Setup         map[string]any
				RealtimeInput struct{ AudioStreamEnd bool }
			}
			if json.Unmarshal(b, &f) != nil {
				return
			}
			if f.Setup != nil {
				tools = f.Setup["tools"] != nil
				if sock.Write(ctx, websocket.MessageBinary, []byte(`{"setupComplete":{}}`)) != nil {
					return
				}
			}
			if f.RealtimeInput.AudioStreamEnd {
				reply(ctx, sock, tools)
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	key := filepath.Join(t.TempDir(), "fake-key")
	if err := os.WriteFile(key, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YAGPT_GEMINI_KEY_FILE", key)
	t.Setenv("YAGPT_GEMINI_WS_URL", strings.Replace(upstream.URL, "http", "ws", 1))
	t.Setenv("YAGPT_VOICE_ENGINE", "gemini_live")
	s := testCore(t)
	s.voice = newVoiceRouter()
	d := &deviceGateway{cfg: deviceConfig{ID: "test", Token: strings.Repeat("a", 64), Provider: "mock", Timezone: "UTC"}}
	s.device = d
	srv := httptest.NewTLSServer(d.handler(s, s.handler()))
	t.Cleanup(srv.Close)
	return d, srv, &connections
}
func mockGeminiPart(ctx context.Context, sock *websocket.Conn, pcm []byte, mime string, last bool) error {
	data, _ := json.Marshal(map[string]any{"serverContent": map[string]any{"modelTurn": map[string]any{"parts": []any{map[string]any{"inlineData": map[string]any{"data": pcm, "mimeType": mime}}}}, "turnComplete": last}})
	return sock.Write(ctx, websocket.MessageBinary, data)
}
func streamRequest(t *testing.T, d *deviceGateway, srv *httptest.Server, path, accept string) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	r, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/device/v1/"+path, bytes.NewReader(turnWAV()))
	r.Header.Set("X-Device-ID", d.cfg.ID)
	r.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	r.Header.Set("Content-Type", "audio/wav")
	r.Header.Set("Accept", accept)
	res, e := srv.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}

const testPCMType = "application/vnd.yagpt.pcm16-stream"

func TestGeminiFirstAudioBeforeTurnComplete(t *testing.T) {
	for _, preview := range []bool{false, true} {
		name := "pcm"
		path := "turn?execute=true&engine=gemini"
		accept := testPCMType
		if preview {
			name = "sse"
			path = "turn-stream?execute=false&engine=gemini"
			accept = "text/event-stream"
		}
		t.Run(name, func(t *testing.T) {
			next := make(chan struct{})
			var released atomic.Bool
			defer func() {
				if !released.Load() {
					close(next)
				}
			}()
			var late atomic.Bool
			d, srv, sessions := localGeminiStream(t, func(ctx context.Context, sock *websocket.Conn, tools bool) {
				if tools == preview {
					t.Error("wrong execution permissions")
				}
				if mockGeminiPart(ctx, sock, bytes.Repeat([]byte{0, 7}, 4801), "audio/pcm;rate=24000", false) != nil {
					return
				}
				select {
				case <-next:
				case <-time.After(750 * time.Millisecond):
					late.Store(true)
				case <-ctx.Done():
					return
				}
				_ = mockGeminiPart(ctx, sock, bytes.Repeat([]byte{0, 8}, 4802), "audio/pcm;rate=24000", true)
			})
			start := time.Now()
			res := streamRequest(t, d, srv, path, accept)
			if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), accept) {
				t.Fatalf("status=%d content=%s", res.StatusCode, res.Header.Get("Content-Type"))
			}
			br := bufio.NewReader(res.Body)
			if preview {
				line, err := br.ReadString('\n')
				if err != nil || line != "event: audio\n" {
					t.Fatal("no early SSE audio", err)
				}
			} else {
				var n uint32
				if err := binary.Read(br, binary.LittleEndian, &n); err != nil || n == 0 || n > 65536 {
					t.Fatal("invalid early frame", err, n)
				}
				first := make([]byte, n)
				if _, err := io.ReadFull(br, first); err != nil || first[1] != 7 {
					t.Fatal("missing initial samples", err)
				}
			}
			t.Log("first data:", time.Since(start))
			if late.Load() {
				t.Fatal("Core waited for final frame")
			}
			close(next)
			released.Store(true)
			tail, e := io.ReadAll(br)
			if e != nil {
				t.Fatal(e)
			}
			if preview {
				if !bytes.Contains(tail, []byte("event: completed")) || !bytes.Contains(tail, []byte("event: audio")) {
					t.Fatal("missing final SSE events")
				}
			} else if len(tail) < 8 || !bytes.Equal(tail[len(tail)-4:], make([]byte, 4)) {
				t.Error("missing PCM completion")
			}
			if sessions.Load() != 1 || d.turnOK.Load() != 1 {
				t.Errorf("sessions=%d success=%d", sessions.Load(), d.turnOK.Load())
			}
		})
	}
}

func TestGeminiStreamPartialFailureNeverRetries(t *testing.T) {
	for _, preview := range []bool{true, false} {
		d, srv, sessions := localGeminiStream(t, func(ctx context.Context, sock *websocket.Conn, _ bool) {
			_ = mockGeminiPart(ctx, sock, bytes.Repeat([]byte{7, 7}, 3600), "audio/pcm;rate=24000", false)
		})
		path := "turn?engine=gemini&execute=true"
		if preview {
			path = "turn-stream?engine=gemini"
		}
		res := streamRequest(t, d, srv, path, testPCMType)
		b, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != 200 || len(b) == 0 || sessions.Load() != 1 || d.turnOK.Load() != 0 {
			t.Errorf("status=%d length=%d sessions=%d err=%v", res.StatusCode, len(b), sessions.Load(), e)
		}
		if preview {
			if !bytes.Contains(b, []byte("event: error")) || bytes.Contains(b, []byte("event: completed")) {
				t.Error("incorrect partial SSE")
			}
		} else if len(b) > 4 && bytes.Equal(b[len(b)-4:], make([]byte, 4)) {
			t.Error("false success marker")
		}
	}
}
