package main

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDiagnosticHistoryAndPrivacy(t *testing.T) {
	c := testCore(t)
	if w := call(c, "GET", "/v1/diagnostics", "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if r := c.diagnostics(); r.Wake != nil || len(r.Samples) != 0 {
		t.Fatal("unconfigured")
	}
	c.device = &deviceGateway{}
	for i := range 75 {
		c.events.record("turn", "error", time.Duration(i)*time.Millisecond, "private-station", "private-provider", "private-model")
		c.device.history.firstAudio(uint64(i))
		ms := int64(21)
		c.device.observeTelemetry(&deviceTelemetry{WakeCounts: &[8]uint32{1, 2, 3, 4, 5, 6, 7, uint32(i/2 + 1)}, WakeFirstPCM: &ms})
	}
	w := call(c, "GET", "/v1/diagnostics", "", true)
	var r diagnosticReport
	if w.Code != 200 || strings.Contains(w.Body.String(), "private") || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatal("diagnostics endpoint")
	}
	if len(r.Samples) != 60 || len(r.Requests) != 60 || len(r.CoreFirst) != 60 || r.CoreFirst[0] != 15 || r.Wake["played"] != 5 || r.Wake["interrupted"] != 7 || r.Events["turn.error"] != 75 {
		t.Fatal("bounded series/counters")
	}
	if r.Samples[0].First != nil || r.Samples[1].First == nil || r.Samples[2].First != nil {
		t.Fatal("duplicate/omitted timing")
	}
	if c.diagnostics().Samples[59].At != c.diagnostics().Samples[59].At {
		t.Fatal("poll mutated history")
	}
}
func TestWakeCountersStrict(t *testing.T) {
	for _, val := range []string{"[]", "[1]", "[0,1,2,3,4,5,6,7,8]", "[0,1,2,3,4,5,6,null]", "[0,1,2,3,4,5,6,-1]", "[0,1,2,3,4,5,6,4294967296]", "{}", "null"} {
		if _, err := parseTelemetry([]byte(`{"client_version":"0.9.0","wake_counts":` + val + "}")); err == nil {
			t.Fatal(val)
		}
	}
	d, err := parseTelemetry([]byte(`{"client_version":"0.9.0","wake_counts":[0,1,2,3,4,5,6,7],"wake_listener":"recognizing"}`))
	if err != nil || d.WakeCounts[7] != 7 {
		t.Fatal(err)
	}
}
func TestConcurrentDiagnostics(t *testing.T) {
	c := testCore(t)
	c.device = new(deviceGateway)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			for range 100 {
				c.device.observeTelemetry(&deviceTelemetry{})
				c.device.history.firstAudio(uint64(i))
				_ = c.diagnostics()
			}
		})
	}
	wg.Wait()
}
