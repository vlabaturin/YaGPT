package main

import "testing"

func TestVoiceTimingHasLimitedValues(t *testing.T) {
	for _, val := range []string{"-1", "120000", "null", "1.1", "true", "\"5\"", "0", "119999"} {
		b := []byte(`{"client_version":"0.9.0","wake_listener":"speaking","wake_event":"interrupted","wake_first_pcm_ms":` + val + `}`)
		s, e := parseTelemetry(b)
		if (e == nil) != (val == "0" || val == "119999") || (e == nil && s.WakeFirstPCM == nil) {
			t.Fatalf("value %s err %v", val, e)
		}
	}
}
