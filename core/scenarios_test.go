package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func scenarioFixture(t *testing.T) *core {
	t.Helper()
	old := dataDir
	dataDir = t.TempDir()
	t.Cleanup(func() { dataDir = old })
	c := testCore(t)
	c.alarms.now = func() time.Time { return time.Date(2026, 1, 16, 21, 30, 0, 0, time.UTC) }
	return c
}

const exampleRule = `{"when":"Чай готов!","enabled":true,"allow_device":false,"if":{"days":"weekdays","timezone":"Europe/Moscow","from":"22:00","until":"07:00"},"then":{"kind":"timer","seconds":80,"text":"Чай"}}`
const exampleBook = `{"revision":"initial","rules":[` + exampleRule + `]}`

func TestJarvisScenarios(t *testing.T) {
	c := scenarioFixture(t)
	const path = "/v1/jarvis/scenarios"
	if w := call(c, "GET", path, "", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := call(c, "PUT", path, exampleBook, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := call(c, "PUT", path, exampleBook, true)
	var book scenarioBook
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &book) != nil || book.Rules[0].When != "чай готов" || book.Revision == "initial" {
		t.Fatal(w.Body)
	}
	if st, e := os.Stat(filepath.Join(dataDir, "jarvis-scenarios.json")); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("permissions")
	}
	if w = call(c, "PUT", path, exampleBook, true); w.Code != 409 {
		t.Fatal(w.Code)
	}
	if w = call(c, "POST", "/v1/commands", `{"text":"Джарвис чай готов","execute":true,"scenario_revision":"stale"}`, true); w.Code != 409 {
		t.Fatal(w.Code)
	}
	for _, text := range []string{"чай готов", "Джарвис чай", "Джарвис чай готов сейчас", "Джарвис чай готов"} {
		w = call(c, "POST", "/v1/commands", `{"text":"`+text+`"}`, true)
		var out localCommand
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Executed || (out.Action != nil) != (text == "Джарвис чай готов") {
			t.Fatal(text, w.Body)
		}
	}
	if len(c.alarms.values) != 0 {
		t.Fatal("preview executed")
	}
	w = call(c, "POST", "/v1/commands", `{"text":"JARVIS  Чай ГОТОВ.","execute":true}`, true)
	if w.Code != 200 || len(c.alarms.values) != 1 || c.alarms.values[0].Label != "Чай" {
		t.Fatal(w.Body)
	}
	d := &deviceGateway{cfg: deviceConfig{ID: "test", Token: strings.Repeat("c", 64), Timezone: "Europe/Moscow"}}
	run := func() localCommand {
		req := httptest.NewRequest("POST", "/device/v1/commands", strings.NewReader(`{"text":"джарвис чай готов","execute":true}`))
		req.Header.Set("X-Device-ID", "test")
		req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
		out := httptest.NewRecorder()
		d.handler(c, c.handler()).ServeHTTP(out, req)
		var x localCommand
		if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &x) != nil {
			t.Fatal(out.Code, out.Body)
		}
		return x
	}
	if x := run(); x.Executed || x.Action != nil {
		t.Fatal("device permissions")
	}
	book.Rules[0].AllowDevice = true
	raw, _ := json.Marshal(book)
	if call(c, "PUT", path, string(raw), true).Code != 200 || !run().Executed {
		t.Fatal("authorized execution")
	}
}
func TestScenarioActionsAndConditions(t *testing.T) {
	c := scenarioFixture(t)
	start := time.Date(2026, 1, 16, 19, 0, 0, 0, time.UTC)
	cond := scenarioCondition{"Europe/Moscow", "weekdays", "22:00", "07:00"}
	for _, tc := range []struct {
		m   int
		yes bool
	}{{-1, false}, {0, true}, {539, true}, {540, false}, {1440, false}, {3 * 1440, true}} {
		if cond.matches(start.Add(time.Duration(tc.m)*time.Minute)) != tc.yes {
			t.Fatal(tc.m)
		}
	}
	var rule scenarioRule
	if e := json.Unmarshal([]byte(exampleRule), &rule); e != nil {
		t.Fatal(e)
	}
	book := scenarioBook{Revision: "initial", Rules: []scenarioRule{rule}}
	for _, tc := range []struct {
		action scenarioAction
		code   int
	}{
		{scenarioAction{Kind: "note", Text: "Не забыть"}, 200},
		{scenarioAction{Kind: "ha", EntityID: "light.test", Action: "turn_on"}, 409},
		{scenarioAction{Kind: "announce", Text: "Готово"}, 503},
	} {
		t.Setenv("YAGPT_TTS_ENGINE", "off")
		book.Rules[0].Then = tc.action
		raw, _ := json.Marshal(book)
		w := call(c, "PUT", "/v1/jarvis/scenarios", string(raw), true)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &book) != nil {
			t.Fatal(w.Code, w.Body)
		}
		if w = call(c, "POST", "/v1/commands", `{"text":"джарвис чай готов","execute":true}`, true); w.Code != tc.code {
			t.Fatal(tc, w.Code, w.Body)
		}
	}
	if w := call(c, "GET", "/v1/notes", "", true); !strings.Contains(w.Body.String(), "Не забыть") {
		t.Fatal(w.Body)
	}
}
func TestScenarioRejectsUnsafeConfig(t *testing.T) {
	c := scenarioFixture(t)
	for _, pair := range [][2]string{{"80", "0"}, {"07:00", "7:00"}, {"07:00", "22:00"}, {"weekdays", "sometimes"}, {"Europe/Moscow", "Local"}, {"Чай готов!", "Jarvis запрос"}, {"timer", "shell"}, {exampleRule, exampleRule + "," + exampleRule}, {`"seconds":80`, `"seconds":80,"url":"https://example.invalid"`}} {
		if w := call(c, "PUT", "/v1/jarvis/scenarios", strings.Replace(exampleBook, pair[0], pair[1], 1), true); w.Code != 400 {
			t.Fatalf("%v: %d", pair, w.Code)
		}
	}
	var wg sync.WaitGroup
	codes := make(chan int, 5)
	for range 5 {
		wg.Go(func() { codes <- call(c, "PUT", "/v1/jarvis/scenarios", exampleBook, true).Code })
	}
	wg.Wait()
	close(codes)
	ok := 0
	for code := range codes {
		if code == 200 {
			ok++
		} else if code != 409 {
			t.Fatal(code)
		}
	}
	if ok != 1 {
		t.Fatal("non-atomic revision")
	}
}
