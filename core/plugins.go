package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
)

var pluginID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
var pluginActions = map[string]bool{"say": true, "timer": true, "media": true, "ha": true}

type pluginManifest struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Actions []string `json:"actions"`
}

func (p pluginManifest) valid() bool {
	if !pluginID.MatchString(p.ID) || !textOK(p.Name, 80) || !textOK(p.Version, 32) || len(p.Actions) == 0 || len(p.Actions) > 8 { return false }
	seen := map[string]bool{}
	for _, a := range p.Actions { if !pluginActions[a] || seen[a] { return false }; seen[a] = true }
	return true
}

func loadPluginManifests(dir string) ([]pluginManifest, error) {
	entries, e := os.ReadDir(dir)
	if errors.Is(e, os.ErrNotExist) { return []pluginManifest{}, nil }
	if e != nil { return nil, e }
	out := []pluginManifest{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" { continue }
		path := filepath.Join(dir, entry.Name())
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 8192 { return nil, errors.New("invalid plugin manifest") }
		raw, e := os.ReadFile(path); if e != nil { return nil, errors.New("invalid plugin manifest") }
		var p pluginManifest; d := json.NewDecoder(bytes.NewReader(raw)); d.DisallowUnknownFields()
		if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || !p.valid() { return nil, errors.New("invalid plugin manifest") }
		out = append(out, p)
	}
	sort.Slice(out, func(i,j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *core) registerPlugins(m *http.ServeMux) {
	m.HandleFunc("GET /v1/jarvis/plugins", s.protected(func(w http.ResponseWriter, r *http.Request) {
		plugins, e := loadPluginManifests(filepath.Join(dataDir, "plugins")); if e != nil { fail(w, 500, "plugin_storage", "Plugin manifests unavailable"); return }
		respond(w, 200, map[string]any{"plugins": plugins, "action_whitelist": []string{"say", "timer", "media", "ha"}})
	}))
}
