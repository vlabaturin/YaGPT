package main

import (
	"context"
	"encoding/json"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestUsageAuthenticatedLocal(t *testing.T) {
	c := testCore(t)
	if w := call(c, "GET", "/v1/usage", "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	c.work(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), func(ctx context.Context) {
		var live liveUsage
		for _, fragment := range []string{`{"totalTokenCount":3}`, `{"totalTokenCount":15}`, `{"totalTokenCount":15}`, `{"totalTokenCount":"not numeric"}`, `{"totalTokenCount":-7}`} {
			live.observe([]byte(fragment))
		}
		live.finish(ctx)
		recordRealtimeUsage(ctx, []byte(`{"usage":{"total_tokens":25}}`))
		observeProviderHTTP(ctx, usageChatGPT, &http.Response{StatusCode: 429, Header: http.Header{"X-Ratelimit-Remaining-Tokens": {"0"}, "X-Secret": {"private"}}})
		stream := "data: " + `{"type":"response.output_text.delta","delta":"private","response":{"usage":{"total_tokens":128}}}` + "\n\ndata: " + `{"type":"response.completed","response":{"usage":{"total_tokens":42}}}` + "\n\n"
		if _, err := readDeltaStream(ctx, strings.NewReader(stream), true, func(string) error { return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := readChatResponseContext(ctx, "application/json", strings.NewReader(`{"object":"response","status":"completed","usage":{"total_tokens":8},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"private"}]}]}`)); err != nil {
			t.Fatal(err)
		}
	})
	w := call(c, "GET", "/v1/usage", "", true)
	var out map[string]usageStats
	if w.Code != 200 || strings.Contains(w.Body.String(), "private") || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatal("usage output")
	}
	if g := out["gemini"]; g.Total != 15 || g.Reports != 1 || g.Remaining != nil {
		t.Fatal(g)
	}
	if g := out["chatgpt"]; g.Total != 50 || g.Reports != 2 || g.Remaining == nil || *g.Remaining != 0 || g.RateLimits != 1 {
		t.Fatal(g)
	}
	if g := out["openai_realtime"]; g.Total != 25 || g.Reports != 1 {
		t.Fatal(g)
	}
}
func TestGeminiUsageOverWS(t *testing.T) {
	localGeminiStream(t, func(ctx context.Context, sock *websocket.Conn, _ bool) {
		for _, s := range []string{`{"usageMetadata":{"totalTokenCount":12}}`, `{"usageMetadata":{"totalTokenCount":23}}`, `{"usageMetadata":{"totalTokenCount":"oops"}}`} {
			_ = sock.Write(ctx, websocket.MessageText, []byte(s))
		}
		_ = mockGeminiPart(ctx, sock, make([]byte, 24000), "audio/pcm;rate=24000", true)
	})
	var m usageMeter
	_, e := newGeminiVoice().Exchange(m.bind(t.Context()), turnWAV())
	if e != nil {
		t.Fatal(e)
	}
	if stats := m.snapshot()["gemini"]; stats.Reports != 1 || stats.Total != 23 {
		t.Fatal(stats)
	}
}
func TestUsageNoCrossCore(t *testing.T) {
	var a, b usageMeter
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 100 {
				recordTokens(a.bind(t.Context()), usageGemini, 3)
				_ = a.snapshot()
			}
		})
	}
	wg.Wait()
	if a.snapshot()["gemini"].Total != 3000 || b.snapshot()["gemini"].Total != 0 {
		t.Fatal("isolation")
	}
}
