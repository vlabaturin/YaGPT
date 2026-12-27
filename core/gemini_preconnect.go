package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// A confirmed standalone name may overlap the question with DNS/TCP/TLS.
// No HTTP request, API key, WebSocket upgrade or session setup is sent here.
// Keep one socket for this gateway only, never proxy-bypass or follow redirects.
type geminiWarm struct {
	mu     sync.Mutex
	busy   bool
	last   time.Time
	addr   string
	socket net.Conn
	expiry *time.Timer
}

func preconnectEnabled() bool { return os.Getenv("YAGPT_GEMINI_PRECONNECT") == "1" }

func directGeminiAddress(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	u.Scheme = "https"
	if proxy, e := http.ProxyFromEnvironment(&http.Request{URL: u}); e != nil || proxy != nil {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func (p *geminiWarm) prepare(ctx context.Context, addr string, dial func(context.Context, string, string) (net.Conn, error), lifetime time.Duration) error {
	p.mu.Lock()
	if p.busy || p.socket != nil || time.Since(p.last) < 3*time.Second {
		p.mu.Unlock()
		return nil
	}
	p.busy, p.last = true, time.Now()
	p.mu.Unlock()
	conn, err := dial(ctx, "tcp", addr)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.busy = false
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		_ = conn.Close()
		return ctx.Err()
	}
	p.addr, p.socket = addr, conn
	p.expiry = time.AfterFunc(lifetime, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.socket == conn {
			p.socket = nil
			_ = conn.Close()
		}
	})
	return nil
}

func (d *deviceGateway) prepareGemini(s *core, w http.ResponseWriter, r *http.Request) {
	if !preconnectEnabled() {
		http.NotFound(w, r)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 || r.URL.RawQuery != "" {
		fail(w, 400, "invalid_prepare", "Expected an empty request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	g := s.streamGemini(ctx, "gemini")
	if g == nil || !g.Ready(ctx) {
		fail(w, 503, "unavailable", "Gemini unavailable")
		return
	}
	addr := directGeminiAddress(g.endpoint)
	if addr != "" {
		dialer := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
		if d.warm.prepare(ctx, addr, dialer.DialContext, 6*time.Second) != nil {
			fail(w, 503, "unavailable", "Connection unavailable")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *geminiWarm) take(addr string) net.Conn {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.socket == nil || p.addr != addr {
		return nil
	}
	p.expiry.Stop()
	conn := p.socket
	p.socket = nil
	return conn
}

func (g *geminiVoice) dialOptions() *websocket.DialOptions {
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if g.warm != nil {
		if addr := directGeminiAddress(g.endpoint); addr != "" {
			// Validate the dial target again. Acquire only when net/http
			// actually needs a socket; unused connections keep their expiry.
			c.Transport = &http.Transport{
				IdleConnTimeout: time.Second,
				DialTLSContext: func(ctx context.Context, network, target string) (net.Conn, error) {
					if target != addr {
						return nil, errors.New("unexpected Gemini TLS target")
					}
					if cached := g.warm.take(addr); cached != nil {
						return cached, nil
					}
					d := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS12}}
					return d.DialContext(ctx, network, target)
				},
			}
		}
	}
	return &websocket.DialOptions{HTTPClient: c}
}
