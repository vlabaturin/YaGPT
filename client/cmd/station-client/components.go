package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
)

func (r *jobRunner) component(ctx context.Context, j stationJob) (string, error) {
	if r.c == nil || (j.Component != "airplay" && j.Component != "esphome" && j.Component != "sendspin") {
		return "", errors.New("invalid component")
	}
	r.componentMu.Lock()
	defer r.componentMu.Unlock()
	if j.Operation == "component_stop" {
		if p := r.components[j.Component]; p != nil {
			_ = p.Kill()
			delete(r.components, j.Component)
		}
		return "Компонент остановлен.", nil
	}
	if p := r.components[j.Component]; p != nil {
		_ = p.Kill()
		delete(r.components, j.Component)
	}
	var argv []string
	switch j.Component {
	case "airplay":
		var profile airPlayProfile
		if e := r.c.json(ctx, "GET", "/airplay-profile", nil, &profile); e != nil {
			return "", e
		}
		argv, _ = airPlayArgs(mustJSON(profile), r.c.cfg.ID, false)
	case "esphome":
		var p struct {
			Settings esphomeProfile `json:"settings"`
		}
		if e := r.c.json(ctx, "GET", "/component-profile/esphome", nil, &p); e != nil {
			return "", e
		}
		if !p.Settings.Enabled {
			return "", errors.New("ESPHome disabled")
		}
		argv = []string{"/data/opt/bin/yagpt-station-esphome", "-listen", ":" + strconv.Itoa(p.Settings.Port), "-name", p.Settings.Name, "-model", p.Settings.Model}
		if p.Settings.MACAddress != "" {
			argv = append(argv, "-mac", p.Settings.MACAddress)
		}
		if p.Settings.SuggestedArea != "" {
			argv = append(argv, "-area", p.Settings.SuggestedArea)
		}
	case "sendspin":
		var p struct {
			Settings sendspinProfile `json:"settings"`
		}
		if e := r.c.json(ctx, "GET", "/component-profile/sendspin", nil, &p); e != nil {
			return "", e
		}
		if !p.Settings.Enabled || p.Settings.ServerAddr == "" {
			return "", errors.New("Sendspin server is not configured")
		}
		path := p.Settings.Path
		if path == "" {
			path = "/sendspin"
		}
		name := p.Settings.Name
		if name == "" {
			name = "YaGPT Station"
		}
		out := p.Settings.Output
		if out == "" {
			out = "-"
		}
		argv = []string{"/data/opt/bin/yagpt-station-sendspin", "-server", p.Settings.ServerAddr, "-path", path, "-name", name, "-identity", filepath.Join(r.c.cfg.StateDir, "sendspin", "identity.json"), "-out", out}
	}
	if len(argv) == 0 {
		return "", errors.New("component profile unavailable")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	if e := cmd.Start(); e != nil {
		return "", e
	}
	r.components[j.Component] = cmd.Process
	return "Компонент запущен.", nil
}

type esphomeProfile struct {
	Enabled       bool   `json:"enabled"`
	Name          string `json:"name"`
	MACAddress    string `json:"mac_address"`
	Model         string `json:"model"`
	SuggestedArea string `json:"suggested_area"`
	Port          int    `json:"port"`
}
type sendspinProfile struct {
	Enabled    bool   `json:"enabled"`
	ServerAddr string `json:"server_addr"`
	Path       string `json:"path"`
	Name       string `json:"name"`
	Output     string `json:"output"`
}

func (r *jobRunner) stopComponents() {
	r.componentMu.Lock()
	defer r.componentMu.Unlock()
	for name, p := range r.components {
		_ = p.Kill()
		delete(r.components, name)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
