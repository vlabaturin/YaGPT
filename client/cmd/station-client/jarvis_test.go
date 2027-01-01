package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFollowJarvisScope(t *testing.T) {
	for _, s := range []string{"не Джарвис чай", "Gemini чай", "джарвиса", "обычная фраза"} {
		if _, ok := localJarvisText(s); ok {
			t.Fatal(s)
		}
	}
	if phrase, ok := localJarvisText("Джарвис " + strings.Repeat("я", 300)); !ok || phrase != "" {
		t.Fatal("truncation")
	}
	for _, execute := range []bool{false, true} {
		hits := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits++
			var request struct {
				Text    string
				Execute bool
			}
			if r.URL.Path != "/commands" || json.NewDecoder(r.Body).Decode(&request) != nil || !request.Execute || request.Text != "джарвис чай" {
				t.Error("wrong request")
			}
			json.NewEncoder(w).Encode(map[string]any{"intent": "jarvis", "executed": execute})
		}))
		c := client{base: srv.URL, http: srv.Client(), alarmRefresh: make(chan struct{}, 1)}
		p, ok := localJarvisText("Джарвис  Чай!")
		if !ok {
			t.Fatal("prefix")
		}
		c.dispatchJarvis(context.Background(), p)
		srv.Close()
		if hits != 1 || (len(c.alarmRefresh) == 1) != execute {
			t.Fatal(hits, execute)
		}
	}
}
