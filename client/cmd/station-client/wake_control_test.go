package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWakeStopReceipts(t *testing.T) {
	a := testAlarm(strings.Repeat("a", 32), time.Now().Add(time.Hour))
	a.Kind = "alarm"
	b := testAlarm(strings.Repeat("b", 32), time.Now().Add(time.Minute))
	b.Kind = "timer"
	cache := alarmCache{[]scheduledAlarm{a, b}}
	for _, x := range cache.Alarms {
		receipt := namedStopReceipt(cache, x.Kind)
		if got, ok := resolveNamedStop(cache, receipt); !ok || got != x {
			t.Fatal(got, ok)
		}
		if _, ok := resolveNamedStop(cache, "stop"); ok {
			t.Fatal("unqualified cancellation")
		}
		if _, ok := resolveNamedStop(cache, receipt[:strings.LastIndex(receipt, " ")]+" 1000"); ok {
			t.Fatal("stale action")
		}
		changed := x
		changed.DueAt = time.Now().Add(time.Hour * 3).Format(time.RFC3339Nano)
		if _, ok := resolveNamedStop(alarmCache{[]scheduledAlarm{changed}}, receipt); ok {
			t.Fatal("different due")
		}
		if _, ok := resolveNamedStop(alarmCache{[]scheduledAlarm{x, changed}}, receipt); ok {
			t.Fatal("ambiguous action")
		}
	}
}

func TestWakeAddressedStopUsesSchedulerNotCloud(t *testing.T) {
	for _, kind := range []string{"timer", "alarm"} {
		dir := t.TempDir()
		a := testAlarm(strings.Repeat("a", 32), time.Now().Add(time.Hour))
		a.Kind = kind
		cache := alarmCache{[]scheduledAlarm{a}}
		if e := saveCache(filepath.Join(dir, "alarms-cache.json"), cache); e != nil {
			t.Fatal(e)
		}
		noun := map[string]string{"timer": "таймер", "alarm": "будильник"}[kind]
		c := client{cfg: config{StateDir: dir}, base: "https://fixture.invalid", http: &http.Client{Transport: streamTestRT(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/wake-check" {
				t.Fatal("unexpected cloud call")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{\"kind\":\"gemini\",\"text\":\"gemini стоп " + noun + "\"}"))}, nil
		})}}
		req, e := c.readWake(t.Context(), wakePDMFixture(-40, 95, -30), wakeInput{allowed: func() bool { return true }, stopCapture: func() {}})
		if e != nil || req.kind != "" || len(req.wav) != 0 {
			t.Fatal(req.kind, e)
		}
		commands := make(chan scheduledAlarm, 2)
		backend := c.alarmIO(filepath.Join(dir, "alarms-cache.json"))
		backend.remove = func(_ context.Context, a scheduledAlarm) error { commands <- a; return nil }
		backend.fetch = func(ctx context.Context) ([]scheduledAlarm, error) { <-ctx.Done(); return nil, ctx.Err() }
		stop := startAlarmTest(t, cache, time.Hour, backend)
		if got := waitAlarm(t, commands); got != a {
			t.Fatal(got)
		}
		stop()
		if _, e := os.Stat(backend.commandPath); !os.IsNotExist(e) {
			t.Fatal("command replayable", e)
		}
	}
}

func TestNamedRingStopDoesNotCrossCategory(t *testing.T) {
	for _, ring := range []string{"alarm", "timer", ""} {
		dir := t.TempDir()
		c := client{cfg: config{StateDir: dir}, base: "https://fixture.invalid", http: &http.Client{Transport: streamTestRT(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{\"kind\":\"stop\",\"target\":\"timer\"}"))}, nil
		})}}
		req, _ := c.readWake(t.Context(), wakePDMFixture(-40, 95, -30), wakeInput{ringing: true, ringKind: ring, allowed: func() bool { return true }, stopCapture: func() {}})
		b, _ := os.ReadFile(filepath.Join(dir, "alarm-command"))
		if req.kind != "" || (strings.TrimSpace(string(b)) == "stop") != (ring == "timer") {
			t.Fatal(ring, req.kind, string(b))
		}
	}
}
func TestRunningTimerVisibleWhileAnotherIsPaused(t *testing.T) {
	now := time.Now()
	a := testAlarm("active", now.Add(65*time.Second))
	a.Kind = "timer"
	b := testAlarm("frozen", now.Add(time.Hour))
	b.Kind = "timer"
	b.Paused = true
	b.PausedRemainingSeconds = 121
	cache := alarmCache{[]scheduledAlarm{b, a}}
	if s, ok := cache.timerText(now); !ok || s != "0105" {
		t.Fatal(s)
	}
	cache.Alarms[1].Played = true
	if s, ok := cache.timerText(now); !ok || s != "0201" {
		t.Fatal(s)
	}
}
