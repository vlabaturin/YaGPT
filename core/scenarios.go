package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Scenarios are data, not code. There is no expression interpreter, arbitrary
// destination, recursive command, or provider fallback. Use one explicit action.
type scenarioBook struct {
	Revision string         `json:"revision"`
	Rules    []scenarioRule `json:"rules"`
}
type scenarioRule struct {
	When        string            `json:"when"`
	If          scenarioCondition `json:"if"`
	Then        scenarioAction    `json:"then"`
	Enabled     bool              `json:"enabled"`
	AllowDevice bool              `json:"allow_device"`
}
type scenarioCondition struct {
	Timezone string `json:"timezone"`
	Days     string `json:"days"`
	From     string `json:"from,omitempty"`
	Until    string `json:"until,omitempty"`
}
type scenarioAction struct {
	Kind     string `json:"kind"`
	Text     string `json:"text,omitempty"`
	Seconds  int    `json:"seconds,omitempty"`
	EntityID string `json:"entity_id,omitempty"`
	Action   string `json:"action,omitempty"`
}
type stationCommandKey struct{}
type scenarioStore struct{ mu sync.Mutex }

const scenarioMaxBytes = 15500

func jarvisPhrase(text string) (string, bool) {
	prefix, phrase, _ := strings.Cut(normalizeCommand(text), " ")
	return phrase, prefix == "джарвис" || prefix == "jarvis"
}
func (a scenarioAction) valid() bool {
	if a.Kind == "ha" {
		domain, _, _ := strings.Cut(a.EntityID, ".")
		return a.Text == "" && a.Seconds == 0 && haEntityID.MatchString(a.EntityID) && haContains(haActions[domain], a.Action)
	}
	if a.EntityID != "" || a.Action != "" || strings.IndexFunc(a.Text, unicode.IsControl) >= 0 {
		return false
	}
	if a.Kind == "timer" {
		return textOK(a.Text, 120) && a.Seconds >= 1 && a.Seconds <= timerLimitSeconds
	}
	if a.Seconds != 0 {
		return false
	}
	return noteKind(a.Kind) && noteText(a.Text) || a.Kind == "announce" && announceTextOK(a.Text)
}
func (c scenarioCondition) valid() bool {
	if _, ok := alarmLocation(c.Timezone); !ok {
		return false
	}
	if c.Days != "daily" && c.Days != "weekdays" && c.Days != "weekends" {
		return false
	}
	if c.From == "" && c.Until == "" {
		return true
	}
	valid := func(v string) bool { _, err := time.Parse("15:04", v); return len(v) == 5 && err == nil }
	return c.From != c.Until && valid(c.From) && valid(c.Until)
}
func (c scenarioCondition) matches(now time.Time) bool {
	loc, ok := alarmLocation(c.Timezone)
	if !ok {
		return false
	}
	t := now.In(loc)
	if c.From != "" {
		hm := t.Format("15:04")
		if c.From < c.Until {
			if hm < c.From || hm >= c.Until {
				return false
			}
		} else if hm < c.Until {
			// Overnight periods belong to the day on which they started.
			t = t.AddDate(0, 0, -1)
		} else if hm < c.From {
			return false
		}
	}
	weekend := t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
	return c.Days == "daily" || c.Days == "weekdays" && !weekend || c.Days == "weekends" && weekend
}
func (b *scenarioBook) validate() bool {
	if b.Revision == "" || len(b.Revision) > 64 || b.Rules == nil || len(b.Rules) > 24 {
		return false
	}
	seen := make(map[string]bool)
	for i := range b.Rules {
		v := &b.Rules[i]
		if strings.IndexFunc(v.When, unicode.IsControl) >= 0 {
			return false
		}
		v.When = normalizeCommand(v.When)
		_, prefix := jarvisPhrase(v.When)
		if !textOK(v.When, 100) || prefix || seen[v.When] || !v.If.valid() || !v.Then.valid() {
			return false
		}
		seen[v.When] = true
	}
	return true
}

func loadScenarios() (scenarioBook, error) {
	raw, err := readLocalState(filepath.Join(dataDir, "jarvis-scenarios.json"), scenarioMaxBytes, 0600)
	if errors.Is(err, os.ErrNotExist) {
		return scenarioBook{Revision: "initial", Rules: []scenarioRule{}}, nil
	}
	var book scenarioBook
	if err != nil {
		return book, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&book) != nil || d.Decode(new(any)) != io.EOF || !book.validate() {
		return scenarioBook{}, errors.New("invalid scenarios")
	}
	return book, nil
}
func (s *core) registerScenarios(m *http.ServeMux) {
	for _, route := range []string{"GET /v1/jarvis/scenarios", "PUT /v1/jarvis/scenarios"} {
		m.HandleFunc(route, s.protected(func(w http.ResponseWriter, r *http.Request) {
			var next scenarioBook
			if r.Method == "PUT" {
				if !decode(w, r, &next) {
					return
				}
				if !next.validate() {
					fail(w, 400, "invalid_scenario", "Проверьте фразы, условия, действия и дубликаты.")
					return
				}
			}
			s.scenarios.mu.Lock()
			defer s.scenarios.mu.Unlock()
			book, e := loadScenarios()
			if e != nil {
				fail(w, 500, "scenario_storage", "Не удалось прочитать сценарии.")
				return
			}
			if r.Method == "PUT" {
				if next.Revision != book.Revision {
					fail(w, 409, "scenario_conflict", "Список изменился. Загрузите его заново.")
					return
				}
				next.Revision = rand.Text()
				raw, e := json.Marshal(next)
				if e != nil || len(raw) > scenarioMaxBytes {
					fail(w, 400, "scenario_size", "Список сценариев слишком велик.")
					return
				}
				if savePrivateConfig(filepath.Join(dataDir, "jarvis-scenarios.json"), raw) != nil {
					fail(w, 500, "scenario_storage", "Не удалось сохранить сценарии.")
					return
				}
				book = next
			}
			respond(w, 200, book)
		}))
	}
}
func (s *core) runScenario(w http.ResponseWriter, r *http.Request, h http.Handler, now time.Time, phrase, revision string, execute bool) {
	// Snapshot before dispatch: do not hold a storage lock across a HA request.
	s.scenarios.mu.Lock()
	book, e := loadScenarios()
	s.scenarios.mu.Unlock()
	if e != nil {
		fail(w, 500, "scenario_storage", "Сценарии недоступны.")
		return
	}
	if revision != "" && revision != book.Revision {
		fail(w, 409, "scenario_conflict", "Сценарий изменился. Повторите предпросмотр.")
		return
	}
	device, _ := r.Context().Value(stationCommandKey{}).(bool)
	out := localCommand{Intent: "jarvis", Text: "Активного сценария с такой фразой нет."}
	for _, rule := range book.Rules {
		if !rule.Enabled || rule.When != phrase || device && !rule.AllowDevice {
			continue
		}
		if !rule.If.matches(now) {
			out.Text = "Условия сценария сейчас не выполнены."
			break
		}
		a := rule.Then
		out.Action = map[string]any{"kind": a.Kind, "revision": book.Revision}
		out.Text = "Сценарий подходит. Действие ещё не выполнено."
		if !execute {
			break
		}
		if r.Context().Err() != nil {
			fail(w, 408, "cancelled", "Сценарий отменён.")
			return
		}
		switch a.Kind {
		case "timer":
			alarm, err := s.alarms.createTimer(a.Text, time.Duration(a.Seconds)*time.Second)
			if err != nil {
				writeCommandAlarmError(w, err)
				return
			}
			out.Alarm = &alarm
			out.Text = "Таймер запущен."
		default:
			// Use fixed, existing endpoints. HA rechecks the entity/action allowlist
			// at execution time; announcements obey the normal TTS configuration.
			var path string
			var payload map[string]string
			switch a.Kind {
			case "note", "todo", "shopping":
				path = "/v1/notes"
				payload = map[string]string{"kind": a.Kind, "text": a.Text}
				out.Text = "Запись добавлена."
			case "announce":
				path = "/v1/announce"
				payload = map[string]string{"text": a.Text}
				out.Text = "Объявление поставлено в очередь."
			case "ha":
				path = "/v1/ha/action"
				payload = map[string]string{"entity_id": a.EntityID, "action": a.Action}
				out.Text = "Команда отправлена в Home Assistant."
			default:
				fail(w, 400, "invalid_scenario", "Действие недоступно.")
				return
			}
			raw, _ := json.Marshal(payload)
			code := turnLocal(r.Context(), s, h, "POST", path, raw, nil)
			if code < 200 || code >= 300 {
				if code < 400 || code > 599 {
					code = 502
				}
				fail(w, code, "scenario_action_failed", "Выполнение не подтверждено. Проверьте настройки и результат действия.")
				return
			}
		}
		out.Executed = true
		break
	}
	respond(w, 200, out)
}
