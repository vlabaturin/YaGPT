package main

import (
	"slices"
	"strings"
	"testing"
)

func TestAirPlayArgs(t *testing.T) {
	raw := `{"device_id":"test","settings":{"enabled":true,"name":"Mini 2","interface":"eth0","listen_address":":7000","device":"default","output_delay_ms":0,"initial_volume_db":0}}`
	args, e := airPlayArgs([]byte(raw), "test", false)
	if e != nil || !slices.Equal(args, []string{airPlayReceiver, "-name", "Mini 2", "-interface", "eth0", "-listen", ":7000", "-device", "default", "-output-delay", "0ms", "-volume", "0"}) {
		t.Fatal(args, e)
	}
	for _, change := range [][2]string{{"true", "false"}, {"test", "other"}, {":7000", ":99999"}, {"default", "/tmp/path"}, {"eth0", "--check"}, {"db\":0", "db\":2"}, {"db\":0", "db\":null"}, {"ms\":0", "ms\":6000"}, {"\"enabled\"", "\"binary\""}} {
		if _, e := airPlayArgs([]byte(strings.Replace(raw, change[0], change[1], 1)), "test", false); e == nil {
			t.Fatal(change)
		}
	}
	checked, e := airPlayArgs([]byte(strings.Replace(raw, "true", "false", 1)), "test", true)
	if e != nil || checked[len(checked)-1] != "-check" {
		t.Fatal(e)
	}
}
