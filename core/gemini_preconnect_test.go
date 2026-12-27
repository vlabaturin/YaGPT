package main

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestPreconnectTLSOnlyOnce(t *testing.T) {
	var requests, connects atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer ws.CloseNow()
		_ = ws.Write(r.Context(), websocket.MessageText, []byte("ok"))
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connects.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig
	dialer := tls.Dialer{Config: cfg}
	warm := new(geminiWarm)
	endpoint := strings.Replace(srv.URL, "https", "wss", 1)
	addr := directGeminiAddress(endpoint)
	for range 2 {
		if e := warm.prepare(t.Context(), addr, dialer.DialContext, time.Second*3); e != nil {
			t.Fatal(e)
		}
	}
	if requests.Load() != 0 || connects.Load() != 1 || warm.take("someone-else.invalid:443") != nil {
		t.Fatal("HTTP prefetch, duplicate TLS request or wrong origin")
	}
	g := geminiVoice{endpoint: endpoint, warm: warm}
	ws, _, e := websocket.Dial(t.Context(), endpoint, g.dialOptions())
	if e != nil {
		t.Fatal(e)
	}
	defer ws.CloseNow()
	_, b, e := ws.Read(t.Context())
	if e != nil || string(b) != "ok" || requests.Load() != 1 || connects.Load() != 1 || warm.take(addr) != nil {
		t.Fatal("expected one reused TLS socket", e)
	}
}
func TestUnusedGeminiSocketExpires(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p := new(geminiWarm)
	dial := func(context.Context, string, string) (net.Conn, error) { return a, nil }
	if e := p.prepare(t.Context(), "origin:443", dial, 15*time.Millisecond); e != nil {
		t.Fatal(e)
	}
	if err := b.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, e := b.Read(make([]byte, 1)); e != io.EOF || p.take("origin:443") != nil {
		t.Fatal("expired connection still available", e)
	}
	for _, u := range []string{"ws://example.invalid", "wss://", "wss://user@localhost", "http://localhost:80"} {
		if directGeminiAddress(u) != "" {
			t.Errorf("accepted %q", u)
		}
	}
}
func TestPrepareIsPrivateOptInAndNeverStartsSession(t *testing.T) {
	d, srv, sessions := localGeminiStream(t, func(context.Context, *websocket.Conn, bool) { t.Error("unexpected provider request") })
	for _, tc := range []struct {
		enabled, method, query, body string
		authorized                   bool
		code                         int
	}{
		{"", "POST", "", "", true, 404},
		{"1", "POST", "", "", false, 401},
		{"1", "POST", "?target=bad", "", true, 400},
		{"1", "POST", "", "not-empty", true, 400},
		{"1", "GET", "", "", true, 404},
		{"1", "POST", "", "", true, 204}, // non-TLS mock must be skipped
	} {
		t.Setenv("YAGPT_GEMINI_PRECONNECT", tc.enabled)
		r, _ := http.NewRequestWithContext(t.Context(), tc.method, srv.URL+"/device/v1/turn/prepare"+tc.query, strings.NewReader(tc.body))
		if tc.authorized {
			r.Header.Set("X-Device-ID", d.cfg.ID)
			r.Header.Set("Authorization", "Bearer "+d.cfg.Token)
		}
		res, e := srv.Client().Do(r)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != tc.code || sessions.Load() != 0 || d.turnCount.Load() != 0 {
			t.Errorf("%+v: status=%d sessions=%d", tc, res.StatusCode, sessions.Load())
		}
	}
}
