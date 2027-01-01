package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

const airPlayReceiver = "/data/opt/bin/yagpt-station-airplay"

type airPlayProfile struct {
	DeviceID string `json:"device_id"`
	Settings struct {
		Enabled   bool     `json:"enabled"`
		Name      string   `json:"name"`
		Interface string   `json:"interface"`
		Address   string   `json:"listen_address"`
		Device    string   `json:"device"`
		Delay     *int     `json:"output_delay_ms"`
		Volume    *float64 `json:"initial_volume_db"`
	} `json:"settings"`
}

var airDevice = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.,:=+-]{0,63}$`)
var airInterface = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,31}$`)

// Accept no shell, arbitrary arguments, executable path or identity directory.
// Launch only on an explicit local command, never on a heartbeat or a job.
func airPlayArgs(raw []byte, deviceID string, check bool) ([]string, error) {
	var p airPlayProfile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	invalid := errors.New("invalid AirPlay profile")
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.DeviceID != deviceID || deviceID == "" {
		return nil, invalid
	}
	s := p.Settings
	if !s.Enabled && !check {
		return nil, errors.New("AirPlay disabled in Core")
	}
	host, port, e := net.SplitHostPort(s.Address)
	n, err := strconv.ParseUint(port, 10, 16)
	if e != nil || err != nil || n == 0 || host != "" && net.ParseIP(host).To4() == nil ||
		strings.TrimSpace(s.Name) == "" || len(s.Name) > 63 || strings.ContainsAny(s.Name, "\x00\r\n") ||
		!airDevice.MatchString(s.Device) || s.Interface != "" && !airInterface.MatchString(s.Interface) ||
		s.Delay == nil || *s.Delay < 0 || *s.Delay > 5000 || s.Volume == nil || *s.Volume < -144 || *s.Volume > 0 {
		return nil, invalid
	}
	argv := []string{airPlayReceiver, "-name", s.Name, "-interface", s.Interface, "-listen", s.Address, "-device", s.Device,
		"-output-delay", strconv.Itoa(*s.Delay) + "ms", "-volume", strconv.FormatFloat(*s.Volume, 'f', -1, 64)}
	if check {
		argv = append(argv, "-check")
	}
	return argv, nil
}
func (c *client) runAirPlay(ctx context.Context, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--check" {
		return errors.New("airplay-run [--check]")
	}
	raw, _, err := c.request(ctx, "GET", "/airplay-profile", "", nil, 4096)
	if err != nil {
		return err
	}
	argv, err := airPlayArgs(raw, c.cfg.ID, len(args) == 1)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return syscall.Exec(airPlayReceiver, argv, os.Environ())
}
