package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleConfigIsValid(t *testing.T) {
	cfg, err := Load("../../examples/nps.json")
	if err != nil {
		t.Fatal(err)
	}
	if cl := cfg.ClassOf("BMW_M4_GT3"); cl == nil || cl.Name != "GT3" {
		t.Fatalf("class lookup failed: %+v", cl)
	}
	if on, _ := cfg.PitSpeedLimit("ks_monza66", ""); on {
		t.Fatal("historic track should have no speed limit")
	}
	if on, kmh := cfg.PitSpeedLimit("ks_vallelunga", "club"); !on || kmh != 60 {
		t.Fatalf("vallelunga limit = %v %v", on, kmh)
	}
	if on, kmh := cfg.PitSpeedLimit("ks_spa", ""); !on || kmh != 80 {
		t.Fatalf("default limit = %v %v", on, kmh)
	}
	if cfg.TracksFile != filepath.Join("nps-data", "tracks.json") {
		t.Fatalf("default tracks file = %q", cfg.TracksFile)
	}
}

func TestValidationCatchesMistakes(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "c.json")
		os.WriteFile(p, []byte(s), 0o644)
		return p
	}
	cases := map[string]string{
		`{"track_limitz": {}}`: "unknown field",
		`{"track_limits": {"enabled": true, "strikes": 0, "sessions": ["race"], "penalty": {"type": "time", "seconds": 5}}}`: "strikes must be at least 1",
		`{"track_limits": {"enabled": true, "strikes": 3, "sessions": ["rase"], "penalty": {"type": "time", "seconds": 5}}}`: "unknown session",
		`{"pit_lane": {"enabled": true, "speed_limit_kmh": 60, "speeding_penalty": {"type": "time"}}}`:                       "seconds must be > 0",
		`{"penalties": {"unserved_action": "ban", "serve_within_laps": 3}}`:                                                  "unserved_action",
		`{"tracks": {"monza": {"pit_lane": [[0,0],[1,1]]}}}`:                                                                 "at least 3 points",
	}
	for in, want := range cases {
		_, err := Load(write(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n  want error containing %q, got %v", in, want, err)
		}
	}
}

func TestTracksFileIsMerged(t *testing.T) {
	dir := t.TempDir()
	tf := filepath.Join(dir, "tracks.json")
	os.WriteFile(tf, []byte(`{"ks_monza": {"pit_lane": [[0,0],[1,0],[1,1]]}}`), 0o644)
	cf := filepath.Join(dir, "c.json")
	os.WriteFile(cf, []byte(`{"client": {"token": "t"}, "tracks_file": "`+filepath.ToSlash(tf)+`"}`), 0o644)
	cfg, err := Load(cf)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tracks["ks_monza"].PitLane) != 3 {
		t.Fatal("tracks file not merged")
	}
}
