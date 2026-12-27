package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDeviceTimerMutationBindsToDeadline(t *testing.T) {
	s := testCore(t)
	d := &deviceGateway{cfg: deviceConfig{ID: "test", Token: strings.Repeat("a", 64), Provider: "mock", Timezone: "UTC"}}
	s.device = d
	h := d.handler(s, s.handler())
	a, e := s.alarms.createTimer("tea", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	call := func(path, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/device/v1/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+d.cfg.Token)
		r.Header.Set("X-Device-ID", d.cfg.ID)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d: %s", w.Code, want, w.Body.String())
		}
	}
	base := "alarms/" + a.ID + "/"
	now := url.QueryEscape(a.DueAt.Format(time.RFC3339Nano))
	stale := url.QueryEscape(a.DueAt.Add(-time.Hour).Format(time.RFC3339Nano))
	call(base+"pause?due_at=bad", "", 400)
	call(base+"pause?due_at="+stale, "", 409)
	call(base+"pause?due_at="+now, "", 200)
	call(base+"resume?due_at="+stale, "", 409)
	if rows := s.alarms.list("timer", false); len(rows) != 1 || !rows[0].Paused {
		t.Fatal(rows)
	}
	cmd, _ := json.Marshal(map[string]any{"text": "отмени таймер " + a.ID, "execute": true, "occurrence": map[string]any{"id": a.ID, "due_at": a.DueAt}})
	call("commands", string(cmd), 200)
	if rows := s.alarms.list("timer", false); len(rows) != 0 {
		t.Fatal(rows)
	}
}
