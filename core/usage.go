package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Only allow provider-supplied aggregate counts, never request bodies, IDs,
// keys, free-form errors or billing estimates. A Core restart clears this meter.
type usageProvider uint8

const (
	usageGemini usageProvider = iota
	usageChatGPT
	usageRealtime
	usageCount
)

type usageKey struct{}
type usageMeter struct {
	mu        sync.Mutex
	providers [usageCount]usageStats
}
type usageStats struct {
	Reports    uint64     `json:"reports"`
	Total      uint64     `json:"total_tokens"`
	LastAt     *time.Time `json:"last_at,omitempty"`
	RateLimits uint64     `json:"rate_limits"`
	LimitedAt  *time.Time `json:"limited_at,omitempty"`
	Remaining  *uint64    `json:"remaining_tokens,omitempty"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

func (m *usageMeter) bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, usageKey{}, m)
}
func (m *usageMeter) snapshot() map[string]usageStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return map[string]usageStats{"gemini": m.providers[usageGemini], "chatgpt": m.providers[usageChatGPT], "openai_realtime": m.providers[usageRealtime]}
}
func updateUsage(ctx context.Context, provider usageProvider, apply func(*usageStats, time.Time)) {
	m, _ := ctx.Value(usageKey{}).(*usageMeter)
	if m == nil || provider >= usageCount {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	apply(&m.providers[provider], time.Now().UTC())
}

// Do not let a malformed optional statistic invalidate a working audio stream.
func tokenCount(provider usageProvider, raw json.RawMessage) uint64 {
	if len(raw) == 0 || len(raw) > 65536 {
		return 0
	}
	var u struct {
		Total  uint64 `json:"total_tokens"`
		Gemini uint64 `json:"totalTokenCount"`
	}
	if json.Unmarshal(raw, &u) != nil {
		return 0
	}
	n := u.Total
	if provider == usageGemini {
		n = u.Gemini
	}
	if n > 1<<31 {
		return 0
	}
	return n
}
func recordTokens(ctx context.Context, provider usageProvider, n uint64) {
	if n == 0 {
		return
	}
	updateUsage(ctx, provider, func(s *usageStats, now time.Time) {
		s.Total += n
		s.Reports++
		s.LastAt = &now
	})
}
func recordLimit(ctx context.Context, provider usageProvider) {
	updateUsage(ctx, provider, func(s *usageStats, now time.Time) {
		s.RateLimits++
		s.LimitedAt = &now
	})
}
func observeProviderHTTP(ctx context.Context, provider usageProvider, r *http.Response) {
	if r == nil {
		return
	}
	if r.StatusCode == http.StatusTooManyRequests {
		recordLimit(ctx, provider)
	}
	// This is a snapshot of a token rate window, NOT a subscription balance.
	if v, err := strconv.ParseUint(r.Header.Get("X-RateLimit-Remaining-Tokens"), 10, 52); err == nil {
		updateUsage(ctx, provider, func(s *usageStats, now time.Time) { s.Remaining = &v; s.ObservedAt = &now })
	}
}

// Gemini Live may repeat cumulative usage on several frames of a single turn.
type liveUsage uint64

func (u *liveUsage) observe(raw json.RawMessage) {
	if n := tokenCount(usageGemini, raw); n > 0 {
		*u = liveUsage(n)
	}
}
func (u *liveUsage) finish(ctx context.Context) { recordTokens(ctx, usageGemini, uint64(*u)) }

func recordRealtimeUsage(ctx context.Context, raw json.RawMessage) {
	var resp struct{ Usage json.RawMessage }
	if json.Unmarshal(raw, &resp) == nil {
		recordTokens(ctx, usageRealtime, tokenCount(usageRealtime, resp.Usage))
	}
}
