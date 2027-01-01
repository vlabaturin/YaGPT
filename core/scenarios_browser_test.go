package main

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestInsightsAndScenariosBrowser(t *testing.T) {
	if os.Getenv("YAGPT_BROWSER_TEST") != "1" {
		t.Skip("explicit isolated browser test")
	}
	c := scenarioFixture(t)
	c.device = new(deviceGateway)
	for i := range 5 {
		ms := int64(100 + 2*i)
		load := uint64(450 + i)
		rss := uint64(1024 * 12)
		c.device.observeTelemetry(&deviceTelemetry{WakeCounts: &[8]uint32{1, 2, 3, 4, 0, 0, 0, uint32(i + 1)}, WakeFirstPCM: &ms, deviceExtraMetrics: deviceExtraMetrics{Load1Milli: &load, RTTMS: &ms}, RSS: &rss})
		c.device.history.firstAudio(uint64(ms))
		c.events.record("turn", "error", time.Second, "", "", "")
	}
	recordTokens(c.usage.bind(t.Context()), usageGemini, 987)
	srv := httptest.NewServer(c.handler())
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "node", "scripts/insights-ui.js", srv.URL, t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser: %v: %s", err, out)
	}
	items, e := newNoteStore(dataDir + "/notes.json").load()
	if e != nil || len(items) != 1 || items[0].Text != "Проверка" {
		t.Fatal("preview or execution count")
	}
}
