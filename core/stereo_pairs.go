package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type stereoPairStore struct {
	path string
	mu   sync.Mutex
}
type stereoPairFile struct {
	Pairs map[string][]string `json:"pairs"`
}

func (st *stereoPairStore) load() (stereoPairFile, error) {
	f := stereoPairFile{Pairs: map[string][]string{}}
	b, e := readLocalState(st.path, 32<<10, 0600)
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return f, nil
		}
		return f, e
	}
	if json.Unmarshal(b, &f) != nil || f.Pairs == nil || len(f.Pairs) > 16 {
		return stereoPairFile{}, errors.New("invalid stereo pairs")
	}
	for id, members := range f.Pairs {
		if !pairIDOK(id) || len(members) != 2 || members[0] == members[1] || !deviceIDPattern.MatchString(members[0]) || !deviceIDPattern.MatchString(members[1]) {
			return stereoPairFile{}, errors.New("invalid stereo pair")
		}
	}
	return f, nil
}
func (st *stereoPairStore) save(f stereoPairFile) error {
	b, e := json.Marshal(f)
	if e != nil { return e }
	return savePrivateConfig(st.path, append(b, '\n'))
}
func pairIDOK(s string) bool {
	return len(s) >= 1 && len(s) <= 32 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func (s *core) registeredOnline(id string) bool {
	if s.device != nil && s.device.snapshot().ID == id { return s.device.online() }
	if s.registry == nil { return false }
	s.registry.mu.RLock()
	defer s.registry.mu.RUnlock()
	for _, row := range s.registry.records {
		if row.ID == id && !row.Revoked {
			state := s.registry.runtime[id]
			return state != nil && state.seen.Load() != 0 && time.Since(time.Unix(0, state.seen.Load())) < 35*time.Second
		}
	}
	return false
}
func (s *core) registeredDevice(id string) bool {
	if s.device != nil && s.device.snapshot().ID == id { return true }
	if s.registry == nil { return false }
	s.registry.mu.RLock()
	defer s.registry.mu.RUnlock()
	for _, row := range s.registry.records { if row.ID == id && !row.Revoked { return true } }
	return false
}

func (s *core) registerStereoPairs(m *http.ServeMux) {
	st := &stereoPairStore{path: filepath.Join(dataDir, "stereo-pairs.json")}
	s.stereo = st
	m.HandleFunc("GET /v1/stereo-pairs", s.protected(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock(); defer st.mu.Unlock()
		f, e := st.load(); if e != nil { fail(w, 500, "stereo_storage", "Stereo pair storage unavailable"); return }
		respond(w, 200, f)
	}))
	m.HandleFunc("PUT /v1/stereo-pairs/{pair}", s.protected(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("pair")
		var in struct { Members []string `json:"members"` }
		if !pairIDOK(id) || !decode(w, r, &in) || len(in.Members) != 2 || in.Members[0] == in.Members[1] || !deviceIDPattern.MatchString(in.Members[0]) || !deviceIDPattern.MatchString(in.Members[1]) || !s.registeredDevice(in.Members[0]) || !s.registeredDevice(in.Members[1]) {
			fail(w, 400, "invalid_pair", "A stereo pair needs two different registered devices")
			return
		}
		st.mu.Lock(); defer st.mu.Unlock()
		f, e := st.load(); if e != nil { fail(w, 500, "stereo_storage", "Stereo pair storage unavailable"); return }
		f.Pairs[id] = in.Members
		if e = st.save(f); e != nil { fail(w, 500, "stereo_storage", "Stereo pair storage unavailable"); return }
		respond(w, 200, map[string]any{"id": id, "members": in.Members})
	}))
	m.HandleFunc("POST /v1/stereo-pairs/{pair}/jobs", s.protected(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock(); f, e := st.load(); st.mu.Unlock()
		members := f.Pairs[r.PathValue("pair")]
		if e != nil || len(members) != 2 { fail(w, 404, "pair_not_found", "Unknown stereo pair"); return }
		var p jobRequest
		if !decode(w, r, &p) || !p.valid() || !pairPlaybackOperation(p.Operation) { fail(w, 400, "invalid_pair_job", "Only playback and volume commands can fan out"); return }
		jobs, online := []stationJob{}, []string{}
		for _, member := range members {
			if !s.registeredOnline(member) { continue }
			j, e := s.jobQueue.enqueueExplicit(member, p, 120*time.Second)
			if e != nil { fail(w, 503, "pair_job", "Could not queue stereo pair job"); return }
			jobs, online = append(jobs, j), append(online, member)
		}
		if len(online) == 0 { fail(w, 409, "pair_offline", "Both stereo pair members are offline"); return }
		status := "queued"; if len(online) != 2 { status = "partial" }
		respond(w, 200, map[string]any{"status": status, "members": members, "online": online, "jobs": jobs})
	}))
}

func pairPlaybackOperation(op string) bool {
	switch op { case "media_play", "radio_play", "soundcloud_play", "youtube_play", "volume_set", "volume_up", "volume_down", "volume_get": return true }
	return false
}
