package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWakeAddressedControlMode(t *testing.T) {
	s := wakeTestCore(t)
	for _, tc := range []struct{ mode, text, kind, target string }{
		{"ring", "gemini стоп таймер", "stop", "timer"},
		{"ring", "gpt стоп будильник", "stop", "alarm"},
		{"ring", "стоп будильник", "stop", "alarm"},
		{"ring", "gemini команда", "", ""},
		{"idle", "gemini стоп таймер", "gemini", ""},
		{"idle", "cancel", "cancel", ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-YaGPT-Wake-Mode") != tc.mode {
				t.Error("wrong mode")
			}
			json.NewEncoder(w).Encode(map[string]string{"text": tc.text})
		}))
		wakeASRURL = srv.URL + "/recognize"
		w := postAudio(t, s, "wake-check?mode="+tc.mode)
		srv.Close()
		var got struct{ Kind, Target string }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Kind != tc.kind || got.Target != tc.target {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}
