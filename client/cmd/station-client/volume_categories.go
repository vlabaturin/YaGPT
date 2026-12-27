package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

type categoryVolumes struct {
	Music  int `json:"music"`
	Alarm  int `json:"alarm"`
	Speech int `json:"speech"`
	Timer  int `json:"timer"`
}

var categoryVolumesMu sync.Mutex

func defaultCategoryVolumes() categoryVolumes {
	return categoryVolumes{Music: 100, Alarm: 30, Speech: 100, Timer: 30}
}

func validCategoryVolume(v int) bool { return v >= 0 && v <= 100 }

// Remember one verified snapshot for the daemon, including legacy files
// installed before the recovery copy existed. Protected by categoryVolumesMu.
var lastVolumes struct {
	dir    string
	values categoryVolumes
}

func readVolumes(path string) (categoryVolumes, error) {
	var v categoryVolumes
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return v, e
	}
	defer f.Close()
	invalid := errors.New("invalid category volume store")
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 4096 {
		return v, invalid
	}
	raw, e := bounded(f, 4096)
	if e != nil {
		return v, invalid
	}
	// A partial write, null or a repeated key must not restore full gain.
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return v, invalid
	}
	fields := map[string]*int{"music": &v.Music, "alarm": &v.Alarm, "speech": &v.Speech, "timer": &v.Timer}
	for d.More() {
		key, e := d.Token()
		name, ok := key.(string)
		if e != nil || !ok || fields[name] == nil {
			return v, invalid
		}
		var n *int
		if d.Decode(&n) != nil || n == nil || !validCategoryVolume(*n) {
			return v, invalid
		}
		*fields[name] = *n
		delete(fields, name)
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return v, invalid
	}
	return v, nil
}

// Caller holds categoryVolumesMu. Only a genuinely new store gets the
// installation defaults; recovery is never treated as a fresh install.
func loadCategoryVolumes(dir string) categoryVolumes {
	if dir == "" {
		return defaultCategoryVolumes()
	}
	v, err := readVolumes(filepath.Join(dir, "volumes.json"))
	if err == nil {
		lastVolumes.dir, lastVolumes.values = dir, v
		return v
	}
	if lastVolumes.dir == dir {
		return lastVolumes.values
	}
	v, backupErr := readVolumes(filepath.Join(dir, "volumes.last-good.json"))
	if backupErr == nil {
		lastVolumes.dir, lastVolumes.values = dir, v
		return v
	}
	if os.IsNotExist(err) && os.IsNotExist(backupErr) {
		return defaultCategoryVolumes()
	}
	v = defaultCategoryVolumes()
	v.Speech = 30
	return v
}

func saveCategoryVolumes(dir string, v categoryVolumes) error {
	if dir == "" || !validCategoryVolume(v.Music) || !validCategoryVolume(v.Alarm) || !validCategoryVolume(v.Speech) || !validCategoryVolume(v.Timer) {
		return errors.New("invalid category volume")
	}
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if e = atomicWrite(filepath.Join(dir, "volumes.json"), b); e != nil {
		return e
	}
	lastVolumes.dir, lastVolumes.values = dir, v
	// The primary setting is committed. A failed backup must not prompt a
	// caller to repeat a relative volume change.
	if e = atomicWrite(filepath.Join(dir, "volumes.last-good.json"), b); e != nil {
		logWarnf("volume: could not refresh recovery copy")
	}
	return nil
}

func categoryVolume(dir, target string) int {
	if target != "music" && target != "alarm" && target != "speech" && target != "timer" {
		return 100
	}
	categoryVolumesMu.Lock()
	defer categoryVolumesMu.Unlock()
	v := loadCategoryVolumes(dir)
	switch target {
	case "music":
		return v.Music
	case "alarm":
		return v.Alarm
	case "timer":
		return v.Timer
	default:
		return v.Speech
	}
}

func updateCategoryVolume(dir, op, target string, value *int) (msg string, valueNow int, err error) {
	if dir == "" || (target != "music" && target != "alarm" && target != "speech" && target != "timer") {
		return "", 0, errors.New("invalid volume target")
	}
	categoryVolumesMu.Lock()
	defer categoryVolumesMu.Unlock()
	v := loadCategoryVolumes(dir)
	get := func() int {
		switch target {
		case "music":
			return v.Music
		case "alarm":
			return v.Alarm
		case "timer":
			return v.Timer
		default:
			return v.Speech
		}
	}
	set := func(n int) {
		switch target {
		case "music":
			v.Music = n
		case "alarm":
			v.Alarm = n
		case "timer":
			v.Timer = n
		default:
			v.Speech = n
		}
	}
	label := map[string]string{"music": "музыки", "alarm": "будильника", "speech": "ассистента", "timer": "таймера"}[target]
	switch op {
	case "volume_get":
		return fmt.Sprintf("Громкость %s: %d процентов.", label, get()), get(), nil
	case "volume_set":
		if value == nil || *value < 0 || *value > 100 {
			return "", 0, errors.New("invalid volume value")
		}
		set(*value)
	case "volume_up", "volume_down":
		step := 10
		if value != nil {
			if *value < 1 || *value > 20 {
				return "", 0, errors.New("invalid relative volume")
			}
			step = *value
		}
		n := get()
		if op == "volume_up" {
			n += step
		} else {
			n -= step
		}
		if n < 0 {
			n = 0
		}
		if n > 100 {
			n = 100
		}
		set(n)
	default:
		return "", 0, errors.New("unsupported volume operation")
	}
	if e := saveCategoryVolumes(dir, v); e != nil {
		return "", 0, e
	}
	return fmt.Sprintf("Громкость %s установлена на %d процентов.", label, get()), get(), nil
}

// Use basis points until the final PCM sample. Rounding the squared
// speech curve to whole percents would silence settings 1 through 9.
func speechGainBP(percent int) int {
	p := min(100, max(0, percent))
	return p * p
}

// Whole percents are for human-readable diagnostics only.
func speechGainPercent(percent int) int { return speechGainBP(percent) / 100 }

func attenuatePCM16(pcm []byte, gainBP int) {
	if gainBP >= 10000 {
		return
	}
	if gainBP <= 0 {
		clear(pcm)
		return
	}
	for i := 0; i+1 < len(pcm); i += 2 {
		s := int(int16(binary.LittleEndian.Uint16(pcm[i:]))) * gainBP
		if s < 0 {
			s -= 5000
		} else {
			s += 5000
		}
		binary.LittleEndian.PutUint16(pcm[i:], uint16(int16(s/10000)))
	}
}

// Find the data payload independently of the order of ancillary chunks.
// Validate external WAVs before playback; tests also use tiny PCM fixtures.
func wavPCM16(b []byte) ([]byte, uint32) {
	if len(b) < 44 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, 0
	}
	var data []byte
	var rate uint32
	for off := 12; off+8 <= len(b); {
		n := int(binary.LittleEndian.Uint32(b[off+4:]))
		start := off + 8
		if n < 0 || n > len(b)-start {
			return nil, 0
		}
		p := b[start : start+n]
		switch string(b[off : off+4]) {
		case "fmt ":
			if n < 16 || binary.LittleEndian.Uint16(p) != 1 || binary.LittleEndian.Uint16(p[14:]) != 16 {
				return nil, 0
			}
			rate = binary.LittleEndian.Uint32(p[4:])
		case "data":
			data = p
		}
		off = start + n + n%2
	}
	if rate == 0 {
		return nil, 0
	}
	return data, rate
}

func scaleWAVGain(b []byte, gainBP int) []byte {
	if gainBP >= 10000 {
		return b
	}
	out := bytes.Clone(b)
	data, _ := wavPCM16(out)
	attenuatePCM16(data, gainBP)
	return out
}

func scaleWAVPCM(b []byte, percent int) []byte {
	return scaleWAVGain(b, min(100, max(0, percent))*100)
}

func playAtVolume(ctx context.Context, b []byte, percent int) error {
	return play(ctx, scaleWAVPCM(b, percent))
}

func playSpeechAtVolume(ctx context.Context, b []byte, percent int) error {
	if !validWAV(b, false) {
		return errors.New("invalid speech WAV")
	}
	return play(ctx, scaleWAVGain(b, speechGainBP(percent)))
}

func gstMusicPipelineFor(mimeType string, percent int) string {
	mpeg := []string{"fdsrc", "fd=0", "!", "mpegaudioparse", "!", "mpg123audiodec", "!", "audioconvert", "!", "audioresample"}
	if mimeType == "audio/mp4" {
		// Firmware GStreamer includes qtdemux, aacparse and faad (no Matroska demuxer).
		mpeg = []string{"fdsrc", "fd=0", "!", "qtdemux", "!", "aacparse", "!", "faad", "!", "audioconvert", "!", "audioresample"}
	} else if mimeType != "" && mimeType != "audio/mpeg" {
		mpeg = []string{"fdsrc", "fd=0", "!", "mpegaudioparse", "!", "mpg123audiodec", "!", "audioconvert", "!", "audioresample"}
	}
	if percent < 0 {
		percent = 100
	}
	pipe := strings.Join(mpeg, " ")
	if percent < 100 {
		pipe += fmt.Sprintf(" ! volume volume=%.4f", float64(percent)/100)
	}
	return pipe + " ! alsasink device=default"
}

func gstMusicPipeline(percent int) string {
	return gstMusicPipelineFor("audio/mpeg", percent)
}
