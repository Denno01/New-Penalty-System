// Package config loads and validates the NPS configuration file.
//
// The file is JSON. Every rule can be changed per event by pointing NPS at a
// different file (nps -config events/monza-6h.json), so league admins can keep
// one file per race format.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Config is the root of the configuration file.
type Config struct {
	Server      Server               `json:"server"`
	DataDir     string               `json:"data_dir"`
	Admins      []string             `json:"admins"` // Steam GUIDs allowed to use !nps chat commands
	Classes     []Class              `json:"classes"`
	TrackLimits TrackLimits          `json:"track_limits"`
	PitLane     PitLane              `json:"pit_lane"`
	Penalties   Penalties            `json:"penalties"`
	Tracks      map[string]TrackData `json:"tracks"` // keyed by "track" or "track/config"
	// TracksFile optionally points to a separate JSON file holding the Tracks
	// map, so recorded pit lanes survive switching event configs.
	TracksFile string `json:"tracks_file"`
}

// Server describes how NPS talks to acServer.
type Server struct {
	// Listen is where acServer sends events: UDP_PLUGIN_ADDRESS in server_cfg.ini.
	Listen string `json:"listen"`
	// ServerAddress is acServer's command port: 127.0.0.1:UDP_PLUGIN_LOCAL_PORT.
	ServerAddress string `json:"server_address"`
	// ForwardAddress optionally chains another plugin (e.g. sTracker) behind NPS.
	ForwardAddress string `json:"forward_address"`
	// ForwardListen is the local address the chained plugin sends commands to.
	ForwardListen string `json:"forward_listen"`
	// RealtimeIntervalMS is how often acServer reports car positions.
	RealtimeIntervalMS int `json:"realtime_interval_ms"`
}

// Class groups car models for multiclass racing.
type Class struct {
	Name  string   `json:"name"`
	Color string   `json:"color"` // hex, used by the client UI
	Cars  []string `json:"cars"`  // car model folder names
}

// PenaltySpec describes a penalty to hand out.
type PenaltySpec struct {
	Type    string `json:"type"`    // "warning", "time", "drive_through", "stop_go"
	Seconds int    `json:"seconds"` // time penalty length, or stop length for stop_go
}

// TrackLimits configures the strike system.
type TrackLimits struct {
	Enabled bool `json:"enabled"`
	// Sessions lists the session types the rule applies to: "practice", "qualify", "race".
	Sessions []string `json:"sessions"`
	// Strikes is how many breaches trigger the penalty. The counter resets to
	// zero only when the penalty is given.
	Strikes int         `json:"strikes"`
	Penalty PenaltySpec `json:"penalty"`
	// UseServerCuts counts acServer's own per-lap cut detection as strikes.
	UseServerCuts bool `json:"use_server_cuts"`
	// MaxStrikesPerLap caps how many strikes one lap can produce (0 = no cap).
	MaxStrikesPerLap int `json:"max_strikes_per_lap"`
}

// PitLane configures pit lane rules and penalty serving.
type PitLane struct {
	Enabled bool `json:"enabled"`
	// Sessions lists the session types where speeding is penalised.
	// Serving drive-throughs and stop-and-gos works in every session.
	Sessions        []string    `json:"sessions"`
	SpeedLimitKmh   float64     `json:"speed_limit_kmh"`
	ToleranceKmh    float64     `json:"tolerance_kmh"`
	SpeedingGraceMS int         `json:"speeding_grace_ms"` // must be over the limit this long
	SpeedingPenalty PenaltySpec `json:"speeding_penalty"`
	StopSpeedKmh    float64     `json:"stop_speed_kmh"` // below this the car counts as stopped
	// TeleportMeters: a position jump bigger than this between two updates is
	// treated as a teleport (e.g. "return to pits"), not a real pit entry.
	TeleportMeters float64 `json:"teleport_meters"`
}

// Penalties configures how drive-throughs and stop-and-gos are served.
type Penalties struct {
	// ServeWithinLaps: laps a driver has to serve a drive-through/stop-and-go.
	ServeWithinLaps int `json:"serve_within_laps"`
	// UnservedAction: "time" (add UnservedSeconds to the result), "dsq", or "kick".
	UnservedAction  string `json:"unserved_action"`
	UnservedSeconds int    `json:"unserved_seconds"`
	// In a lap race, penalties given when fewer than ServeWithinLaps laps
	// remain become time penalties straight away, F1 style.
	ConvertDriveThroughSeconds int `json:"convert_drive_through_seconds"`
	ConvertStopGoExtraSeconds  int `json:"convert_stop_go_extra_seconds"` // added to the stop length
	// ResumeWindowMinutes: when NPS restarts mid-session it restores its saved
	// state if it was written less than this long ago.
	ResumeWindowMinutes int `json:"resume_window_minutes"`
}

// TrackData holds per-track geometry.
type TrackData struct {
	// PitLane is a polygon (x, z world coordinates) around the whole pit lane,
	// from the entry line to the exit line.
	PitLane [][2]float64 `json:"pit_lane"`
}

// Default returns a configuration with sensible league defaults.
func Default() Config {
	return Config{
		Server: Server{
			Listen:             "127.0.0.1:12000",
			ServerAddress:      "127.0.0.1:11000",
			RealtimeIntervalMS: 100,
		},
		DataDir: "nps-data",
		TrackLimits: TrackLimits{
			Enabled:       true,
			Sessions:      []string{"race"},
			Strikes:       3,
			Penalty:       PenaltySpec{Type: "time", Seconds: 5},
			UseServerCuts: true,
		},
		PitLane: PitLane{
			Enabled:         true,
			Sessions:        []string{"race"},
			SpeedLimitKmh:   80,
			ToleranceKmh:    1,
			SpeedingGraceMS: 300,
			SpeedingPenalty: PenaltySpec{Type: "drive_through"},
			StopSpeedKmh:    1,
			TeleportMeters:  60,
		},
		Penalties: Penalties{
			ServeWithinLaps:            3,
			UnservedAction:             "time",
			UnservedSeconds:            30,
			ConvertDriveThroughSeconds: 20,
			ConvertStopGoExtraSeconds:  20,
			ResumeWindowMinutes:        30,
		},
		Tracks: map[string]TrackData{},
	}
}

// Load reads a config file on top of the defaults and validates it.
func Load(path string) (Config, error) {
	cfg := Default()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields() // catch typos in option names
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	if cfg.Tracks == nil {
		cfg.Tracks = map[string]TrackData{}
	}
	if cfg.TracksFile == "" {
		// Pit lanes recorded in-game with "!nps pit" are saved here.
		cfg.TracksFile = filepath.Join(cfg.DataDir, "tracks.json")
	}
	{
		if tb, err := os.ReadFile(cfg.TracksFile); err == nil {
			extra := map[string]TrackData{}
			if err := json.Unmarshal(tb, &extra); err != nil {
				return cfg, fmt.Errorf("tracks file %s: %w", cfg.TracksFile, err)
			}
			for k, v := range extra {
				cfg.Tracks[k] = v
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return cfg, err
		}
	}
	return cfg, cfg.Validate()
}

var penaltyTypes = map[string]bool{"warning": true, "time": true, "drive_through": true, "stop_go": true}

// Validate checks the configuration for mistakes an admin could make.
func (c Config) Validate() error {
	var errs []string
	if c.Server.Listen == "" || c.Server.ServerAddress == "" {
		errs = append(errs, "server.listen and server.server_address are required")
	}
	if (c.Server.ForwardAddress == "") != (c.Server.ForwardListen == "") {
		errs = append(errs, "server.forward_address and server.forward_listen must be set together")
	}
	checkSpec := func(name string, p PenaltySpec) {
		if !penaltyTypes[p.Type] {
			errs = append(errs, fmt.Sprintf("%s.type %q must be warning, time, drive_through or stop_go", name, p.Type))
		}
		if (p.Type == "time" || p.Type == "stop_go") && p.Seconds <= 0 {
			errs = append(errs, fmt.Sprintf("%s.seconds must be > 0 for %s", name, p.Type))
		}
	}
	if c.TrackLimits.Enabled {
		if c.TrackLimits.Strikes < 1 {
			errs = append(errs, "track_limits.strikes must be at least 1")
		}
		checkSpec("track_limits.penalty", c.TrackLimits.Penalty)
		for _, s := range c.TrackLimits.Sessions {
			if SessionTypeFromName(s) < 0 {
				errs = append(errs, fmt.Sprintf("track_limits.sessions: unknown session %q", s))
			}
		}
	}
	if c.PitLane.Enabled {
		if c.PitLane.SpeedLimitKmh <= 0 {
			errs = append(errs, "pit_lane.speed_limit_kmh must be > 0")
		}
		checkSpec("pit_lane.speeding_penalty", c.PitLane.SpeedingPenalty)
		for _, s := range c.PitLane.Sessions {
			if SessionTypeFromName(s) < 0 {
				errs = append(errs, fmt.Sprintf("pit_lane.sessions: unknown session %q", s))
			}
		}
	}
	switch c.Penalties.UnservedAction {
	case "time":
		if c.Penalties.UnservedSeconds <= 0 {
			errs = append(errs, "penalties.unserved_seconds must be > 0")
		}
	case "dsq", "kick":
	default:
		errs = append(errs, "penalties.unserved_action must be time, dsq or kick")
	}
	if c.Penalties.ServeWithinLaps < 1 {
		errs = append(errs, "penalties.serve_within_laps must be at least 1")
	}
	for name, cl := range c.Classes {
		if cl.Name == "" {
			errs = append(errs, fmt.Sprintf("classes[%d].name is required", name))
		}
	}
	for k, t := range c.Tracks {
		if len(t.PitLane) != 0 && len(t.PitLane) < 3 {
			errs = append(errs, fmt.Sprintf("tracks[%q].pit_lane needs at least 3 points", k))
		}
	}
	if len(errs) > 0 {
		return errors.New("invalid config:\n  - " + strings.Join(errs, "\n  - "))
	}
	return nil
}

// SessionTypeFromName maps a session name to acServer's session type byte,
// or -1 if unknown.
func SessionTypeFromName(s string) int {
	switch strings.ToLower(s) {
	case "booking":
		return 0
	case "practice":
		return 1
	case "qualify", "qualifying":
		return 2
	case "race":
		return 3
	}
	return -1
}

// ClassOf returns the class for a car model, or nil.
func (c Config) ClassOf(model string) *Class {
	for i := range c.Classes {
		for _, m := range c.Classes[i].Cars {
			if strings.EqualFold(m, model) {
				return &c.Classes[i]
			}
		}
	}
	return nil
}

// TrackKey builds the key used in Tracks.
func TrackKey(track, layout string) string {
	if layout == "" {
		return track
	}
	return track + "/" + layout
}
