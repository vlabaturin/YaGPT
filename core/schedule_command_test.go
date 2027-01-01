package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestTimerClockNotation(t *testing.T) {
	for in, want := range map[string]int{
		"12:05": 725, "0:01": 1, "60:00": 3600, "1:02:03": 3723,
		"12:5": 0, "1:60": 0, "-1:05": 0, "00:00": 0, "4:70:10": 0, "09:30 завтра": 0,
		"99999999999:00": 0, "0:12:60": 0,
	} {
		got, ok := timerDuration("поставь таймер на " + in)
		if ok != (want != 0) || got != time.Duration(want)*time.Second {
			t.Errorf("%s: got %v, %v want %ds", in, got, ok, want)
		}
	}
	s := testCore(t)
	now := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)
	s.alarms.now = func() time.Time { return now }
	for _, tc := range []struct {
		text string
		want time.Duration
		kind string
	}{{"таймер на 12:05", 725 * time.Second, "timer"}, {"будильник на 12:05", 65 * time.Minute, "alarm"}} {
		b, _ := json.Marshal(map[string]any{"text": tc.text, "execute": true})
		w := call(s, "POST", "/v1/commands", string(b), true)
		var out localCommand
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Executed || out.Alarm == nil || out.Alarm.Kind != tc.kind || out.Alarm.DueAt.Sub(now) != tc.want {
			t.Errorf("%s: %d %s", tc.text, w.Code, w.Body.String())
		}
	}
}

func TestVoiceCancelKeepsWeekdaySchedule(t *testing.T) {
	for _, tc := range []struct {
		repeat string
		days   int
	}{{"daily", 1}, {"weekdays", 3}, {"weekly:mon,fri", 3}} {
		s := testCore(t)
		now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
		s.alarms.now = func() time.Time { return now }
		a, e := s.alarms.createAlarm("рабочий день", now.Add(time.Hour), tc.repeat, "UTC")
		if e != nil {
			t.Fatal(e)
		}
		if p := s.alarms.voiceCancel(a); p != nil {
			t.Fatal(p)
		}
		rows := s.alarms.list("alarm", false)
		if len(rows) != 1 || rows[0].ID != a.ID || !rows[0].DueAt.Equal(a.DueAt.AddDate(0, 0, tc.days)) || rows[0].Repeat != tc.repeat {
			t.Errorf("lost %s: %+v", tc.repeat, rows)
		}
		if p := s.alarms.voiceCancel(a); p == nil || p.code != "stale_occurrence" {
			t.Error("old cancellation replayed")
		}
	}
}

func TestSpokenStopRequiresSpecificTarget(t *testing.T) {
	for _, name := range []string{"стоп", "останови", "отключи", "убери", "удали", "выключи", "отмени"} {
		s := testCore(t)
		if _, err := s.alarms.createTimer("чай", time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := s.alarms.createAlarm("утро", time.Now().Add(time.Hour), "", "UTC"); err != nil {
			t.Fatal(err)
		}
		for _, noun := range []string{"таймер", "будильник"} {
			b, _ := json.Marshal(map[string]any{"text": name + " " + noun, "execute": true})
			w := call(s, "POST", "/v1/commands", string(b), true)
			var out localCommand
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Executed || out.Alarm == nil ||
				(noun == "таймер") != (out.Alarm.Kind == "timer") {
				t.Errorf("%s %s => %d %s", name, noun, w.Code, w.Body.String())
			}
		}
	}
}

func TestVoiceToolTimerStopIsScoped(t *testing.T) {
	s := testCore(t)
	h := s.handler()
	for range 2 {
		if _, e := s.alarms.createTimer("чай", time.Minute); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.alarms.createAlarm("утро", time.Now().Add(time.Hour), "", "UTC"); e != nil {
		t.Fatal(e)
	}
	ctl := func(target string) map[string]any {
		r, e := s.voiceTool(context.Background(), h, "alarm_control", map[string]any{"action": "stop", "target": target})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	if r := ctl("timer"); r["ok"] != false || r["error"] != "ambiguous_target" || len(s.alarms.list("timer", false)) != 2 {
		t.Error(r)
	}
	if r := ctl(""); r["ok"] != false {
		t.Error(r)
	}
	if r := ctl("alarm"); r["ok"] != true || len(s.alarms.list("alarm", false)) != 0 || len(s.alarms.list("timer", false)) != 2 {
		t.Error(r)
	}
}
