// Package store persists the referee's state to disk so that a restart of
// NPS in the middle of a session loses nothing: strikes, pending penalties
// and decisions are all restored.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Penalty statuses.
const (
	StatusPending  = "pending"  // drive-through / stop-and-go still to be served
	StatusServed   = "served"   // served in the pit lane
	StatusApplied  = "applied"  // time penalty or DSQ that goes on the result
	StatusUnserved = "unserved" // not served in time; a follow-up penalty was issued
	StatusRevoked  = "revoked"  // cancelled by a steward
	StatusWarning  = "warning"  // warning only, no effect on the result
)

// Penalty types.
const (
	TypeWarning      = "warning"
	TypeTime         = "time"
	TypeDriveThrough = "drive_through"
	TypeStopGo       = "stop_go"
	TypeDSQ          = "dsq"
)

// Penalty is one decision against a driver.
type Penalty struct {
	ID         int       `json:"id"`
	GUID       string    `json:"guid"`
	Driver     string    `json:"driver"`
	CarModel   string    `json:"car_model"`
	Class      string    `json:"class,omitempty"`
	Type       string    `json:"type"`
	Seconds    int       `json:"seconds,omitempty"`
	Reason     string    `json:"reason"`
	Status     string    `json:"status"`
	IssuedLap  int       `json:"issued_lap"`
	IssuedAt   time.Time `json:"issued_at"`
	ServeByLap int       `json:"serve_by_lap,omitempty"`
	ResolvedAt time.Time `json:"resolved_at,omitempty"`
	Note       string    `json:"note,omitempty"`
	ParentID   int       `json:"parent_id,omitempty"` // set when this replaces an unserved penalty
	// ConvertedFrom is set when a drive-through / stop-and-go became a time penalty.
	ConvertedFrom string `json:"converted_from,omitempty"`
}

// Driver holds per-driver counters for the session.
type Driver struct {
	GUID     string `json:"guid"`
	Name     string `json:"name"`
	CarModel string `json:"car_model"`
	Strikes  int    `json:"strikes"`
	Laps     int    `json:"laps"`
}

// Session describes the session the state belongs to.
type Session struct {
	Key         string    `json:"key"`
	ServerName  string    `json:"server_name"`
	Track       string    `json:"track"`
	TrackConfig string    `json:"track_config"`
	Name        string    `json:"name"`
	Type        byte      `json:"type"`
	Laps        int       `json:"laps"`
	TimeMinutes int       `json:"time_minutes"`
	StartedAt   time.Time `json:"started_at"`
}

// State is everything NPS must not forget during a session.
type State struct {
	Session   Session            `json:"session"`
	UpdatedAt time.Time          `json:"updated_at"`
	NextID    int                `json:"next_id"`
	Penalties []*Penalty         `json:"penalties"`
	Drivers   map[string]*Driver `json:"drivers"`
}

// NewState returns an empty state for a session.
func NewState(s Session) *State {
	return &State{Session: s, NextID: 1, Drivers: map[string]*Driver{}}
}

// Store reads and writes state files under a data directory.
type Store struct{ Dir string }

func (s Store) currentPath() string { return filepath.Join(s.Dir, "current-session.json") }

// Save writes the state atomically (write to temp file, then rename), so a
// crash mid-write can never leave a corrupt file behind.
func (s Store) Save(st *State) error {
	return writeJSONAtomic(s.currentPath(), st)
}

// Load returns the saved state, or nil if there is none.
func (s Store) Load() (*State, error) {
	b, err := os.ReadFile(s.currentPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("store: %s is corrupt: %w", s.currentPath(), err)
	}
	if st.Drivers == nil {
		st.Drivers = map[string]*Driver{}
	}
	return &st, nil
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// WriteReport saves an end-of-session report under results/ and returns its path.
func (s Store) WriteReport(st *State, report any) (string, error) {
	name := fmt.Sprintf("%s_%s_%s.json",
		st.Session.StartedAt.UTC().Format("2006-01-02_15-04"),
		unsafeChars.ReplaceAllString(st.Session.Track, "_"),
		unsafeChars.ReplaceAllString(st.Session.Name, "_"))
	path := filepath.Join(s.Dir, "results", name)
	return path, writeJSONAtomic(path, report)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// WriteJSON is exported for other packages that need atomic JSON writes.
func WriteJSON(path string, v any) error { return writeJSONAtomic(path, v) }
