package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAirPlayProfile(t *testing.T) {
	old := dataDir
	dataDir = t.TempDir()
	defer func() { dataDir = old }()
	c := testCore(t)
	d := &deviceGateway{cfg: deviceConfig{ID: "test", Token: strings.Repeat("b", 64)}}
	c.device = d
	h := d.handler(c, c.handler())
	for _, tc := range []struct {
		input  string
		delay  int
		volume float64
	}{
		{`{"enabled":true}`, 160, 0},
		{`{"enabled":true,"initial_volume_db":-18.5}`, 160, -18.5},
		{`{"enabled":true,"initial_volume_db":0,"output_delay_ms":0}`, 0, 0},
	} {
		body := `{"airplay":` + tc.input + `,"sendspin":{"name":"private_other_component"}}`
		if w := call(c, "PUT", "/v1/components", body, true); w.Code != 200 {
			t.Fatal(w.Code)
		}
		for _, auth := range []bool{false, true} {
			req := httptest.NewRequest("GET", "/device/v1/airplay-profile", nil)
			if auth {
				req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
				req.Header.Set("X-Device-ID", "test")
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if !auth {
				if w.Code != 401 {
					t.Fatal("device auth")
				}
				continue
			}
			var out struct{ Settings airplayComponent }
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "secrets") || !out.Settings.Enabled || out.Settings.InitialVolumeDB != tc.volume || out.Settings.OutputDelayMS != tc.delay {
				t.Fatal("profile mismatch")
			}
		}
	}
}
