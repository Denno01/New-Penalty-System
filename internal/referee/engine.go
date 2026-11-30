// Package referee is the heart of NPS: it turns acServer events into
// decisions (strikes, penalties, penalty serving) and returns the actions
// that should be sent back to the server.
//
// The engine is deterministic: Handle takes an event and the current time and
// returns actions. It never does I/O except through its Store, which makes it
// easy to test and replay.
package referee

import (
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/geo"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

// Actions returned by Handle.
type (
	// ChatTo sends a private message to one car.
	ChatTo struct {
		CarID byte
		Text  string
	}
	// Broadcast sends a message to everyone.
	Broadcast struct{ Text string }
	// Kick removes a car from the server.
	Kick struct{ CarID byte }
	// RequestCarInfo asks acServer who is in a car slot.
	RequestCarInfo struct{ CarID byte }
)

// Persister is the part of store.Store the engine needs.
type Persister interface {
	Save(*store.State) error
	Load() (*store.State, error)
	WriteReport(*store.State, any) (string, error)
}

// Engine is the referee.
type Engine struct {
	cfg   config.Config
	store Persister
	log   *slog.Logger

	st          *store.State
	haveSession bool
	cars        map[byte]*car
	pit         geo.Polygon
	recording   map[byte][][2]float64 // admin car -> pit lane points being recorded
	pitDebug    map[byte]bool         // admins who asked for PIT IN / PIT OUT messages
	ui          uiState               // what the in-game UI still needs to be told
	limitOn     bool                  // pit speed limit active at this track
	limitKmh    float64
	dirty       bool
	saveTracks  func(map[string]config.TrackData) error
}

// New creates an engine. saveTracks is called when an admin records a new
// pit lane; it may be nil.
func New(cfg config.Config, p Persister, log *slog.Logger, saveTracks func(map[string]config.TrackData) error) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{
		cfg:        cfg,
		store:      p,
		log:        log,
		cars:       map[byte]*car{},
		recording:  map[byte][][2]float64{},
		saveTracks: saveTracks,
	}
}

// State exposes the current state (read-only use, e.g. tests and UI feeds).
func (e *Engine) State() *store.State { return e.st }

// StartupActions are sent once when NPS starts, to learn about a session
// that may already be running.
func (e *Engine) StartupActions() []any {
	acts := []any{RequestSessionInfo{}}
	for i := 0; i < 64; i++ {
		acts = append(acts, RequestCarInfo{CarID: byte(i)})
	}
	return acts
}

// RequestSessionInfo asks acServer for the current session.
type RequestSessionInfo struct{}

// Handle processes one event.
func (e *Engine) Handle(ev any, now time.Time) []any {
	var out []any
	switch v := ev.(type) {
	case acudp.SessionInfo:
		out = e.onSession(v, now)
	case acudp.Connection:
		if v.Closed {
			e.onDisconnect(v.CarID)
		} else {
			e.onConnect(v.CarID, v.DriverGUID, v.DriverName, v.CarModel)
		}
	case acudp.CarInfo:
		if v.IsConnected {
			e.onConnect(v.CarID, v.DriverGUID, v.DriverName, v.CarModel)
		}
	case acudp.ClientLoaded:
		if c := e.cars[v.CarID]; c != nil {
			c.loadedAt = now
		}
		out = e.welcome(v.CarID)
	case acudp.CarUpdate:
		out = e.onCarUpdate(v, now)
	case acudp.LapCompleted:
		out = e.onLap(v, now)
	case acudp.Chat:
		if isClientMessage(v.Message) {
			out = e.onClientMessage(v, now)
		} else {
			out = e.onChat(v, now)
		}
	case acudp.EndSession:
		out = e.onEndSession(v, now)
	case acudp.ServerError:
		e.log.Warn("acServer error", "message", v.Message)
	}
	out = append(out, e.flushUI()...)
	if e.dirty && e.st != nil {
		e.st.UpdatedAt = now
		if err := e.store.Save(e.st); err != nil {
			// Never stop refereeing because the disk is unhappy.
			e.log.Error("saving state failed", "err", err)
		}
		e.dirty = false
	}
	return out
}

// ---------- sessions & connections ----------

func sessionKey(v acudp.SessionInfo) string {
	return fmt.Sprintf("%s|%s|%d|%d|%s", v.Track, v.TrackConfig, v.SessionIndex, v.Type, v.Name)
}

func (e *Engine) onSession(v acudp.SessionInfo, now time.Time) []any {
	key := sessionKey(v)
	meta := store.Session{
		Key: key, ServerName: v.ServerName, Track: v.Track, TrackConfig: v.TrackConfig,
		Name: v.Name, Type: v.Type, Laps: int(v.Laps), TimeMinutes: int(v.TimeMinutes), StartedAt: now,
	}
	e.loadTrack(v.Track, v.TrackConfig)

	switch {
	case v.New:
		// A brand-new session always starts clean.
		e.st = store.NewState(meta)
		e.resetLive()
		e.ui.all, e.ui.reset = true, true
		e.log.Info("new session", "track", v.Track, "session", v.Name, "laps", v.Laps)
	case !e.haveSession:
		// Answer to our startup query: try to resume where we left off.
		saved, err := e.store.Load()
		if err != nil {
			e.log.Error("could not load saved state", "err", err)
		}
		window := time.Duration(e.cfg.Penalties.ResumeWindowMinutes) * time.Minute
		if saved != nil && saved.Session.Key == key && now.Sub(saved.UpdatedAt) <= window {
			e.st = saved
			e.st.Session.ServerName = v.ServerName
			e.log.Info("resumed saved session", "session", v.Name,
				"penalties", len(saved.Penalties), "drivers", len(saved.Drivers))
		} else {
			e.st = store.NewState(meta)
			e.log.Info("joined running session", "track", v.Track, "session", v.Name)
		}
	default:
		if e.st.Session.Key != key {
			e.st = store.NewState(meta)
			e.resetLive()
		}
	}
	e.haveSession = true
	e.dirty = true
	return nil
}

func (e *Engine) resetLive() {
	for _, c := range e.cars {
		c.hasLast, c.inPit, c.pass = false, false, nil
	}
}

func (e *Engine) onConnect(id byte, guid, name, model string) {
	c := e.cars[id]
	if c == nil || c.guid != guid {
		c = &car{id: id}
		e.cars[id] = c
	}
	c.guid, c.name, c.model, c.connected = guid, name, model, true
	if e.st != nil {
		d := e.driver(guid)
		d.Name, d.CarModel = name, model
		e.dirty = true
	}
}

func (e *Engine) onDisconnect(id byte) {
	delete(e.cars, id)
	delete(e.recording, id)
}

func (e *Engine) driver(guid string) *store.Driver {
	d := e.st.Drivers[guid]
	if d == nil {
		d = &store.Driver{GUID: guid}
		e.st.Drivers[guid] = d
	}
	return d
}

func (e *Engine) welcome(id byte) []any {
	c := e.cars[id]
	if c == nil {
		return nil
	}
	var out []any
	out = append(out, ChatTo{id, "NPS race control is active on this server."})
	if tl := e.cfg.TrackLimits; tl.Enabled {
		out = append(out, ChatTo{id, fmt.Sprintf("Track limits: %d strikes = %s.", tl.Strikes, describeSpec(tl.Penalty))})
	}
	if e.cfg.PitLane.Enabled {
		if e.limitOn {
			out = append(out, ChatTo{id, fmt.Sprintf("Pit lane speed limit: %.0f km/h.", e.limitKmh)})
		} else {
			out = append(out, ChatTo{id, "No pit lane speed limit at this event."})
		}
	}
	if e.st != nil {
		if d := e.st.Drivers[c.guid]; d != nil && d.Strikes > 0 {
			out = append(out, ChatTo{id, fmt.Sprintf("You have %d/%d track limit strikes.", d.Strikes, e.cfg.TrackLimits.Strikes)})
		}
		for _, p := range e.pendingFor(c.guid) {
			out = append(out, ChatTo{id, fmt.Sprintf("You must serve a %s by lap %d.", typeName(p), p.ServeByLap)})
		}
	}
	return out
}

func (e *Engine) sessionIs(names []string) bool {
	if e.st == nil {
		return false
	}
	for _, n := range names {
		if config.SessionTypeFromName(n) == int(e.st.Session.Type) {
			return true
		}
	}
	return false
}

// ---------- laps & track limits ----------

func (e *Engine) onLap(v acudp.LapCompleted, now time.Time) []any {
	if e.st == nil {
		return nil
	}
	var out []any
	for _, l := range v.Leaderboard {
		if c := e.cars[l.CarID]; c != nil {
			d := e.driver(c.guid)
			if int(l.Laps) != d.Laps {
				d.Laps = int(l.Laps)
				e.dirty = true
			}
		}
	}
	c := e.cars[v.CarID]
	if c == nil {
		return nil
	}
	tl := e.cfg.TrackLimits
	if tl.Enabled && tl.UseServerCuts && v.Cuts > 0 && e.sessionIs(tl.Sessions) {
		n := int(v.Cuts)
		if tl.MaxStrikesPerLap > 0 && n > tl.MaxStrikesPerLap {
			n = tl.MaxStrikesPerLap
		}
		out = append(out, e.addStrikes(c, n, now)...)
	}
	out = append(out, e.checkDeadlines(c, now)...)
	return out
}

// AddStrikes is exported so other detectors (e.g. the CSP client app) can
// report track limit breaches through the same strike system.
func (e *Engine) AddStrikes(carID byte, n int, now time.Time) []any {
	c := e.cars[carID]
	if c == nil || e.st == nil {
		return nil
	}
	out := e.addStrikes(c, n, now)
	out = append(out, e.flushUI()...)
	if e.dirty {
		e.st.UpdatedAt = now
		if err := e.store.Save(e.st); err != nil {
			e.log.Error("saving state failed", "err", err)
		}
		e.dirty = false
	}
	return out
}

func (e *Engine) addStrikes(c *car, n int, now time.Time) []any {
	tl := e.cfg.TrackLimits
	d := e.driver(c.guid)
	var out []any
	e.touch(c.guid)
	for i := 0; i < n; i++ {
		d.Strikes++
		e.dirty = true
		if d.Strikes >= tl.Strikes {
			d.Strikes = 0 // the counter resets only when the limit is breached
			out = append(out, e.issue(c, tl.Penalty, fmt.Sprintf("Track limits (%d strikes)", tl.Strikes), now)...)
		} else {
			left := tl.Strikes - d.Strikes
			msg := fmt.Sprintf("TRACK LIMITS: strike %d/%d. %d more = %s.", d.Strikes, tl.Strikes, left, describeSpec(tl.Penalty))
			if left == 1 {
				msg = fmt.Sprintf("BLACK & WHITE FLAG - track limits %d/%d. Next one = %s.", d.Strikes, tl.Strikes, describeSpec(tl.Penalty))
			}
			kind := "warn"
			if left == 1 {
				kind = "bw"
			}
			out = append(out, msgTo(c.id, kind, msg))
		}
	}
	return out
}

// ---------- penalties ----------

func (e *Engine) className(model string) string {
	if cl := e.cfg.ClassOf(model); cl != nil {
		return cl.Name
	}
	return ""
}

func (e *Engine) racingLapsLeft(d *store.Driver) (int, bool) {
	if e.st.Session.Type != acudp.SessionRace || e.st.Session.Laps <= 0 {
		return 0, false
	}
	return e.st.Session.Laps - d.Laps, true
}

// issue creates a penalty for car c and returns the messages announcing it.
func (e *Engine) issue(c *car, spec config.PenaltySpec, reason string, now time.Time) []any {
	d := e.driver(c.guid)
	p := &store.Penalty{
		ID: e.st.NextID, GUID: c.guid, Driver: c.name, CarModel: c.model, Class: e.className(c.model),
		Type: spec.Type, Seconds: spec.Seconds, Reason: reason, IssuedLap: d.Laps, IssuedAt: now,
	}
	e.st.NextID++
	e.dirty = true

	switch spec.Type {
	case store.TypeWarning:
		p.Status = store.StatusWarning
	case store.TypeTime:
		p.Status = store.StatusApplied
	case store.TypeDriveThrough, store.TypeStopGo:
		p.Status = store.StatusPending
		p.ServeByLap = d.Laps + e.cfg.Penalties.ServeWithinLaps
		if left, ok := e.racingLapsLeft(d); ok && left <= e.cfg.Penalties.ServeWithinLaps {
			e.convertToTime(p, now, "too few laps left to serve it")
		}
	}
	e.st.Penalties = append(e.st.Penalties, p)
	e.log.Info("penalty", "id", p.ID, "driver", p.Driver, "type", p.Type, "seconds", p.Seconds, "reason", reason, "status", p.Status)

	e.touch(p.GUID)
	e.touchPen(p.ID)
	out := []any{e.rc("pen", p, decisionText(p), reason)}
	if p.Status == store.StatusPending {
		out = append(out, msgTo(c.id, "warn", fmt.Sprintf("Serve your %s by the end of lap %d or it becomes %s.",
			typeName(p), p.ServeByLap, e.unservedText())))
	}
	return out
}

// convertToTime turns a drive-through / stop-and-go into a time penalty.
func (e *Engine) convertToTime(p *store.Penalty, now time.Time, why string) {
	orig := typeName(p)
	switch p.Type {
	case store.TypeDriveThrough:
		p.Seconds = e.cfg.Penalties.ConvertDriveThroughSeconds
	case store.TypeStopGo:
		p.Seconds += e.cfg.Penalties.ConvertStopGoExtraSeconds
	}
	p.ConvertedFrom = orig
	p.Type = store.TypeTime
	p.Status = store.StatusApplied
	p.ServeByLap = 0
	p.ResolvedAt = now
	p.Note = fmt.Sprintf("%s converted to %ds: %s", orig, p.Seconds, why)
}

func (e *Engine) unservedText() string {
	switch e.cfg.Penalties.UnservedAction {
	case "dsq", "kick":
		return "a disqualification"
	}
	return fmt.Sprintf("+%ds", e.cfg.Penalties.UnservedSeconds)
}

func (e *Engine) pendingFor(guid string) []*store.Penalty {
	var out []*store.Penalty
	for _, p := range e.st.Penalties {
		if p.GUID == guid && p.Status == store.StatusPending {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (e *Engine) penaltyByID(id int) *store.Penalty {
	for _, p := range e.st.Penalties {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// checkDeadlines handles drive-throughs / stop-and-gos not served in time.
func (e *Engine) checkDeadlines(c *car, now time.Time) []any {
	d := e.driver(c.guid)
	var out []any
	for _, p := range e.pendingFor(c.guid) {
		if d.Laps <= p.ServeByLap {
			continue
		}
		out = append(out, e.unserved(c, p, now)...)
	}
	return out
}

func (e *Engine) unserved(c *car, p *store.Penalty, now time.Time) []any {
	p.Status = store.StatusUnserved
	p.ResolvedAt = now
	e.dirty = true
	spec := config.PenaltySpec{Type: store.TypeTime, Seconds: e.cfg.Penalties.UnservedSeconds}
	if a := e.cfg.Penalties.UnservedAction; a == "dsq" || a == "kick" {
		spec = config.PenaltySpec{Type: store.TypeDSQ}
	}
	np := &store.Penalty{
		ID: e.st.NextID, GUID: p.GUID, Driver: p.Driver, CarModel: p.CarModel, Class: p.Class,
		Type: spec.Type, Seconds: spec.Seconds, Status: store.StatusApplied, IssuedLap: e.driver(p.GUID).Laps,
		IssuedAt: now, ResolvedAt: now, ParentID: p.ID,
		Reason: fmt.Sprintf("%s not served (penalty #%d)", typeName(p), p.ID),
	}
	e.st.NextID++
	e.st.Penalties = append(e.st.Penalties, np)
	e.log.Info("unserved penalty", "id", p.ID, "driver", p.Driver, "follow_up", np.ID)
	e.touch(p.GUID)
	e.touchPen(p.ID)
	e.touchPen(np.ID)
	out := []any{e.rc("unserved", np, decisionText(np), np.Reason)}
	if e.cfg.Penalties.UnservedAction == "kick" && c != nil {
		out = append(out, Kick{c.id})
	}
	return out
}

// ---------- end of session ----------

// Report is the end-of-session summary written to data_dir/results.
type Report struct {
	Session       store.Session    `json:"session"`
	ACResultsFile string           `json:"ac_results_file"`
	Penalties     []*store.Penalty `json:"penalties"`
	TimeByGUID    map[string]int   `json:"time_penalty_seconds_by_guid"`
	Disqualified  []string         `json:"disqualified_guids"`
	GeneratedAt   time.Time        `json:"generated_at"`
}

func (e *Engine) onEndSession(v acudp.EndSession, now time.Time) []any {
	if e.st == nil {
		return nil
	}
	var out []any
	// In a race, anything still pending becomes a time penalty.
	if e.st.Session.Type == acudp.SessionRace {
		for _, p := range e.st.Penalties {
			if p.Status == store.StatusPending {
				e.convertToTime(p, now, "race ended before it was served")
				e.touch(p.GUID)
				e.touchPen(p.ID)
				e.dirty = true
			}
		}
	}
	r := e.BuildReport(now)
	r.ACResultsFile = v.ResultsFile
	if path, err := e.store.WriteReport(e.st, r); err != nil {
		e.log.Error("writing report failed", "err", err)
	} else {
		e.log.Info("session report written", "path", path)
	}
	if n := len(r.Penalties); n > 0 {
		out = append(out, rcInfo(fmt.Sprintf("Session over. %d decisions recorded.", n)))
	}
	return out
}

// BuildReport summarises the session.
func (e *Engine) BuildReport(now time.Time) Report {
	r := Report{Session: e.st.Session, Penalties: e.st.Penalties, TimeByGUID: map[string]int{}, GeneratedAt: now}
	for _, p := range e.st.Penalties {
		if p.Status != store.StatusApplied {
			continue
		}
		switch p.Type {
		case store.TypeTime:
			r.TimeByGUID[p.GUID] += p.Seconds
		case store.TypeDSQ:
			r.Disqualified = append(r.Disqualified, p.GUID)
		}
	}
	return r
}

// ---------- text helpers ----------

func typeName(p *store.Penalty) string {
	switch p.Type {
	case store.TypeDriveThrough:
		return "drive-through"
	case store.TypeStopGo:
		return fmt.Sprintf("%ds stop-and-go", p.Seconds)
	case store.TypeTime:
		return fmt.Sprintf("%ds time penalty", p.Seconds)
	case store.TypeDSQ:
		return "disqualification"
	}
	return "warning"
}

func describeSpec(s config.PenaltySpec) string {
	return typeName(&store.Penalty{Type: s.Type, Seconds: s.Seconds})
}

// decisionText describes a penalty for race control, e.g. "20s time penalty
// (drive-through converted)".
func decisionText(p *store.Penalty) string {
	what := typeName(p)
	if p.ConvertedFrom != "" {
		what += " (" + p.ConvertedFrom + " converted)"
	}
	return what
}
