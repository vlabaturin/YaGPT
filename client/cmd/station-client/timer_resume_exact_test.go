package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResumedTimerKeepsServerOccurrenceOffline(t *testing.T) {
	dir := t.TempDir()
	original := scheduledAlarm{ID: "11223344556677889900112233445566", Kind: "timer", Paused: true, PausedRemainingSeconds: 88, DueAt: time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)}
	current := original
	current.Paused = false
	current.PausedRemainingSeconds = 0
	current.DueAt = time.Now().UTC().Add(88*time.Second - 350*time.Millisecond).Format(time.RFC3339Nano)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/alarms/"+original.ID+"/resume" || r.URL.Query().Get("due_at") != original.DueAt {
			t.Error("resume must target the exact timer")
			http.Error(w, "bad request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(current)
	}))
	defer srv.Close()
	c := client{cfg: config{StateDir: dir}, base: srv.URL, http: srv.Client()}
	hooks := c.alarmIO(filepath.Join(dir, "alarms-cache.json"))
	hooks.fetch = func(context.Context) ([]scheduledAlarm, error) { return nil, errors.New("offline") }
	sent := make(chan scheduledAlarm, 1)
	hooks.save = func(x alarmCache) error {
		if len(x.Alarms) == 1 && !x.Alarms[0].Paused {
			select {
			case sent <- x.Alarms[0]:
			default:
			}
		}
		return nil
	}
	if e := os.WriteFile(hooks.commandPath, []byte("resume"), 0600); e != nil {
		t.Fatal(e)
	}
	stop := startAlarmTest(t, alarmCache{[]scheduledAlarm{original}}, time.Hour, hooks)
	defer stop()
	select {
	case row := <-sent:
		if row.key() != current.key() {
			t.Fatal("resume substituted a different occurrence; later ACK would be stale")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume not committed")
	}
}
