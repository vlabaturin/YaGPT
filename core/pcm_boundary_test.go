package main

import (
	"bytes"
	"context"
	"github.com/coder/websocket"
	"net/http"
	"testing"
)

func TestStreamResamplingAtEveryFrameBoundary(t *testing.T) {
	data := make([]byte, 65540)
	for i := range data {
		data[i] = byte(i*83 + 11)
	}
	for _, length := range []int{12000, 12002, 12004, 65540} {
		for _, n := range []int{2, 4, 6, 16, 40, 640, 1024, 7514, 65536} {
			var out bytes.Buffer
			rs := geminiResampler{emit: func(p []byte) error { out.Write(p); return nil }}
			for i := 0; i < length; i += n {
				if err := rs.write(data[i:min(i+n, length)]); err != nil {
					t.Fatal(err)
				}
			}
			if err := rs.finish(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.Bytes(), resamplePCM16(data[:length], 24000, 16000)) {
				t.Fatalf("split changed audio n=%d length=%d output=%d", n, length, out.Len())
			}
		}
	}
}
func TestGeminiStreamRejectsBadFormatAndQuota(t *testing.T) {
	for _, tc := range []struct {
		mime      string
		n, status int
	}{
		{"audio/pcm;rate=16000", 3200, 502}, {"audio/pcm;rate=24000;channels=2", 3200, 502}, {"audio/pcm", 33, 502}, {"audio/mpeg", 4000, 502}, {"", 0, http.StatusTooManyRequests}} {
		d, srv, sessions := localGeminiStream(t, func(ctx context.Context, sock *websocket.Conn, _ bool) {
			if tc.mime == "" {
				_ = sock.Write(ctx, websocket.MessageText, []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`))
				return
			}
			_ = mockGeminiPart(ctx, sock, make([]byte, tc.n), tc.mime, true)
		})
		res := streamRequest(t, d, srv, "turn?engine=gemini", testPCMType)
		if res.StatusCode != tc.status || sessions.Load() != 1 || d.turnOK.Load() != 0 {
			t.Errorf("%s status=%d sessions=%d", tc.mime, res.StatusCode, sessions.Load())
		}
	}
}
