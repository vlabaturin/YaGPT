package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestVolumeRecoverySafeFallback(t *testing.T) {
	for _, bad := range []string{"{", "null", `{"speech":null}`, `{"speech":1000}`, `{"speech":92} true`, `{"speech":12,"speech":99}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "volumes.json"), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{"speech", "alarm", "timer"} {
			if got := categoryVolume(dir, target); got != 30 {
				t.Errorf("%s on %q: %d", target, bad, got)
			}
		}
	}
}
func TestVolumeRecoveryKeepsLastSettings(t *testing.T) {
	for _, kind := range []string{"corrupt", "perms", "lost", "link"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			for target, value := range map[string]int{"speech": 0, "alarm": 23, "music": 65, "timer": 8} {
				if _, _, err := updateCategoryVolume(dir, "volume_set", target, &value); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(dir, "volumes.json")
			var err error
			switch kind {
			case "corrupt":
				err = os.WriteFile(path, []byte("{"), 0600)
			case "perms":
				err = os.Chmod(path, 0644)
			case "lost":
				err = os.Rename(path, path+".bad")
			case "link":
				if err = os.Rename(path, path+".bad"); err == nil {
					err = os.Symlink(path+".bad", path)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			for target, value := range map[string]int{"speech": 0, "alarm": 23, "music": 65, "timer": 8} {
				if got := categoryVolume(dir, target); got != value {
					t.Errorf("%s: got %d instead of %d", target, got, value)
				}
			}
			if _, got, err := updateCategoryVolume(dir, "volume_up", "alarm", nil); err != nil || got != 33 {
				t.Fatal(got, err)
			}
			if got := categoryVolume(dir, "speech"); got != 0 {
				t.Errorf("unmuted speech: %d", got)
			}
		})
	}
}

func TestSpeechGainHasSubPercentPrecision(t *testing.T) {
	b := wavFromPCM16k([]int16{10000, -10000})
	for i := 0; i <= 100; i++ {
		scaled := scaleWAVGain(b, speechGainBP(i))
		for j, sign := range []int{1, -1} {
			if got := int(int16(binary.LittleEndian.Uint16(scaled[44+j*2:]))); got != sign*i*i {
				t.Fatalf("volume=%d sample=%d", i, got)
			}
		}
	}
}
func TestVolumeRecoveryFromDisk(t *testing.T) {
	dir := t.TempDir()
	n := 12
	if _, _, err := updateCategoryVolume(dir, "volume_set", "speech", &n); err != nil {
		t.Fatal(err)
	}
	// Read as a new process without a hot in-memory record.
	second := t.TempDir()
	data, err := os.ReadFile(filepath.Join(dir, "volumes.last-good.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(second, "volumes.last-good.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := categoryVolume(second, "speech"); got != 12 {
		t.Fatalf("recovered %d", got)
	}
}
