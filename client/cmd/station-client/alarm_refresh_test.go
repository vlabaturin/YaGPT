package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A snapshot taken before the voice command must not hide a new 5s
// timer until the next 30s heartbeat, even if it completes late.
func TestVoiceRefreshDiscardsInFlightAlarmSnapshot(t *testing.T) {
	c := client{alarmRefresh: make(chan struct{}, 1)}
	entered := make(chan struct{})
	release := make(chan struct{})
	got := make(chan alarmCache, 2)
	var calls atomic.Int32
	a := testAlarm("new", time.Now().Add(5*time.Second))
	a.Kind = "timer"
	io := alarmIO{now: time.Now, refresh: c.alarmRefresh, retry: time.Second,
		fetch: func(ctx context.Context) ([]scheduledAlarm, error) {
			if calls.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return nil, nil
			}
			return []scheduledAlarm{a}, nil
		},
		save: func(cache alarmCache) error { got <- cache; return nil },
	}
	stop := startAlarmTest(t, alarmCache{}, 30*time.Second, io)
	defer stop()
	waitAlarm(t, entered)
	c.refreshAlarms()
	// Wait until the scheduler has observed the refresh while fetch is blocked.
	deadline := time.Now().Add(time.Second)
	for len(c.alarmRefresh) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	cache := waitAlarm(t, got)
	if len(cache.Alarms) != 1 || cache.Alarms[0].ID != "new" || calls.Load() != 2 {
		t.Fatal(cache, calls.Load())
	}
	if text, ok := cache.timerText(time.Now()); !ok || text == "0000" {
		t.Fatal(text, ok)
	}
}
func TestExecutableTurnRequestsScheduleEvenOnLostReply(t *testing.T) {
	c := client{alarmRefresh: make(chan struct{}, 1), base: "https://fixture.invalid", http: &http.Client{Transport: streamTestRT(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{"Content-Type": {turnPCMMedia}}}, nil
	})}}
	for _, execute := range []bool{false, true} {
		err := c.receiveSpeech(t.Context(), wavFromPCM16k(make([]int16, 16000)), execute, "", "gemini", nil)
		if err == nil || (len(c.alarmRefresh) > 0) != execute {
			t.Fatal(execute, err)
		}
	}
}
