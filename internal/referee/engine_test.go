package referee

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/geo"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

// memStore keeps the state as JSON, exactly like the file store, so the
// resume test also proves the state survives serialisation.
type memStore struct {
	saved   []byte
	reports []any
}

func (m *memStore) Save(s *store.State) error {
	b, err := json.Marshal(s)
	m.saved = b
	return err
}

func (m *memStore) Load() (*store.State, error) {
	if m.saved == nil {
		return nil, nil
	}
	var s store.State
	return &s, json.Unmarshal(m.saved, &s)
}
func (m *memStore) WriteReport(_ *store.State, r any) (string, error) {
	m.reports = append(m.reports, r)
	return "mem", nil
}

// Test track: the pit lane is a box x 0..200, z -5..5; the racing line runs
// at z = 30 next to it.
const (
	mario byte = 1
	luca  byte = 2
	admin byte = 9
)

type harness struct {
	t   *testing.T
	e   *Engine
	st  *memStore
	now time.Time
	out []any
	lap map[byte]uint16
}

func testConfig() config.Config {
	cfg := config.Default()
	cfg.Admins = []string{"guid-admin"}
	cfg.Classes = []config.Class{{Name: "GT3", Cars: []string{"gt3_car"}}}
	cfg.Tracks = map[string]config.TrackData{"test_track": {PitLane: [][2]float64{{0, -5}, {200, -5}, {200, 5}, {0, 5}}}}
	cfg.PitLane.Source = "zone"
	cfg.Client.Token = "tok"
	return cfg
}

func newHarness(t *testing.T, cfg config.Config, sessType byte, laps uint16) *harness {
	h := &harness{t: t, st: &memStore{}, now: time.Date(2026, 11, 30, 20, 0, 0, 0, time.UTC), lap: map[byte]uint16{}}
	h.e = New(cfg, h.st, nil, nil)
	h.ev(acudp.SessionInfo{New: true, Track: "test_track", Name: "Race", Type: sessType, Laps: laps})
	h.ev(acudp.Connection{DriverName: "Mario Rossi", DriverGUID: "guid-mario", CarID: mario, CarModel: "gt3_car"})
	h.ev(acudp.Connection{DriverName: "Luca Bianchi", DriverGUID: "guid-luca", CarID: luca, CarModel: "gt3_car"})
	h.ev(acudp.Connection{DriverName: "Steward", DriverGUID: "guid-admin", CarID: admin, CarModel: "gt3_car"})
	return h
}

func (h *harness) ev(ev any) []any {
	out := h.e.Handle(ev, h.now)
	h.out = append(h.out, out...)
	return out
}

func (h *harness) tick(d time.Duration) { h.now = h.now.Add(d) }

// update sends one position update at (x, z) with speed kmh along +x.
func (h *harness) update(id byte, x, z, kmh float64) []any {
	return h.ev(acudp.CarUpdate{CarID: id, Pos: acudp.Vec3{X: float32(x), Z: float32(z)},
		Velocity: acudp.Vec3{X: float32(kmh / 3.6)}})
}

// lapDone completes a lap for id with the given number of cuts.
func (h *harness) lapDone(id byte, cuts byte) []any {
	h.lap[id]++
	return h.ev(acudp.LapCompleted{CarID: id, LapTimeMS: 100000, Cuts: cuts,
		Leaderboard: []acudp.LeaderboardEntry{{CarID: id, Laps: h.lap[id]}}})
}

// pitPass drives car id along the racing line, through the pit lane at
// pitKmh (stopping for stop if > 0), and back onto the track.
func (h *harness) pitPass(id byte, pitKmh float64, stop time.Duration) []any {
	var out []any
	step := 100 * time.Millisecond
	// Start well before the pit entry, so a jump from wherever the car was
	// is long forgotten (teleport window) when it reaches the pit lane.
	for x := -120.0; x <= 220; x += 2 {
		z := 30.0
		speed := 150.0
		if x >= 0 && x <= 200 {
			z, speed = 0, pitKmh
		}
		out = append(out, h.update(id, x, z, speed)...)
		h.tick(step)
		if x == 100 && stop > 0 {
			for t := time.Duration(0); t <= stop; t += step {
				out = append(out, h.update(id, x, z, 0)...)
				h.tick(step)
			}
		}
	}
	return out
}

func texts(acts []any) string {
	var b strings.Builder
	for _, a := range acts {
		switch v := a.(type) {
		case ChatTo:
			fmt.Fprintf(&b, "[to %d] %s\n", v.CarID, v.Text)
		case Broadcast:
			fmt.Fprintf(&b, "[all] %s\n", v.Text)
		case Kick:
			fmt.Fprintf(&b, "[kick %d]\n", v.CarID)
		}
	}
	return b.String()
}

func (h *harness) penalties(guid string) []*store.Penalty {
	var out []*store.Penalty
	for _, p := range h.e.State().Penalties {
		if p.GUID == guid {
			out = append(out, p)
		}
	}
	return out
}

func TestTrackLimitsStrikesAndReset(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)

	out := texts(h.lapDone(mario, 1))
	if !strings.Contains(out, "strike 1/3") {
		t.Fatalf("first strike message missing:\n%s", out)
	}
	out = texts(h.lapDone(mario, 1))
	if !strings.Contains(out, "BLACK & WHITE FLAG") {
		t.Fatalf("black & white warning missing:\n%s", out)
	}
	out = texts(h.lapDone(mario, 1))
	if !strings.Contains(out, "[all] #nps rc|pen|1|Mario Rossi|GT3|5s time penalty|Track limits (3 strikes)") || !strings.Contains(out, "#nps tag|1|+5s") {
		t.Fatalf("penalty broadcast missing:\n%s", out)
	}
	if d := h.e.State().Drivers["guid-mario"]; d.Strikes != 0 {
		t.Fatalf("strikes should reset to 0 after the penalty, got %d", d.Strikes)
	}
	// Two cuts in one lap count as two strikes.
	h.lapDone(mario, 2)
	if d := h.e.State().Drivers["guid-mario"]; d.Strikes != 2 {
		t.Fatalf("want 2 strikes, got %d", d.Strikes)
	}
	// Luca is unaffected.
	if d := h.e.State().Drivers["guid-luca"]; d.Strikes != 0 {
		t.Fatal("other driver got strikes")
	}
	r := h.e.BuildReport(h.now)
	if r.TimeByGUID["guid-mario"] != 5 {
		t.Fatalf("report time = %v", r.TimeByGUID)
	}
}

func TestTrackLimitsOnlyInConfiguredSessions(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionPractice, 0)
	h.lapDone(mario, 3)
	if d := h.e.State().Drivers["guid-mario"]; d.Strikes != 0 {
		t.Fatalf("practice should not count strikes, got %d", d.Strikes)
	}
}

func TestPitSpeedingGivesDriveThroughWhichCanBeServed(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.lapDone(mario, 0)

	out := texts(h.pitPass(mario, 95, 0))
	if !strings.Contains(out, "drive-through|Pit lane speeding (95 km/h") {
		t.Fatalf("speeding penalty missing:\n%s", out)
	}
	ps := h.penalties("guid-mario")
	if len(ps) != 1 || ps[0].Status != store.StatusPending || ps[0].ServeByLap != 4 {
		t.Fatalf("unexpected penalties: %+v", ps[0])
	}
	// The penalty was given on this pass, so it cannot be served on it.
	if ps[0].Status != store.StatusPending {
		t.Fatal("penalty served on the pass it was given")
	}
	h.lapDone(mario, 0)
	out = texts(h.pitPass(mario, 79, 0))
	if !strings.Contains(out, "rc|served|1|Mario Rossi|GT3|SERVED: drive-through") {
		t.Fatalf("drive-through not served:\n%s", out)
	}
	if ps[0].Status != store.StatusServed {
		t.Fatalf("status = %s", ps[0].Status)
	}
}

func TestSpeedingWithinToleranceAndGraceIsFine(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.pitPass(mario, 80.9, 0) // limit 80 + tolerance 1
	if n := len(h.penalties("guid-mario")); n != 0 {
		t.Fatalf("got %d penalties for a legal pass", n)
	}
}

func TestDriveThroughWithStopIsNotServedAndBecomesUnserved(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt Causing a collision"})
	out := texts(h.pitPass(mario, 60, 3*time.Second))
	if !strings.Contains(out, "Drive-through NOT served") {
		t.Fatalf("expected not-served message:\n%s", out)
	}
	for i := 0; i < 3; i++ {
		h.lapDone(mario, 0)
	}
	if p := h.penalties("guid-mario")[0]; p.Status != store.StatusPending {
		t.Fatalf("should still be pending on the deadline lap, got %s", p.Status)
	}
	out = texts(h.lapDone(mario, 0))
	if !strings.Contains(out, "rc|unserved|1|Mario Rossi|GT3|30s time penalty|drive-through not served (penalty #1)") {
		t.Fatalf("unserved follow-up missing:\n%s", out)
	}
	ps := h.penalties("guid-mario")
	if ps[0].Status != store.StatusUnserved || ps[1].ParentID != 1 {
		t.Fatalf("unexpected: %+v %+v", ps[0], ps[1])
	}
}

func TestStopAndGo(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen 1 sg10"})
	out := texts(h.pitPass(mario, 60, 5*time.Second))
	if !strings.Contains(out, "Stop-and-go NOT served") {
		t.Fatalf("short stop accepted:\n%s", out)
	}
	out = texts(h.pitPass(mario, 60, 10*time.Second))
	if !strings.Contains(out, "SERVED: 10s stop-and-go") {
		t.Fatalf("stop-and-go not served:\n%s", out)
	}
}

func TestTeleportToPitsDoesNotServe(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	h.update(mario, 500, 30, 200) // far out on track
	h.tick(100 * time.Millisecond)
	h.update(mario, 100, 0, 0) // "return to pits"
	for x := 100.0; x <= 220; x += 2 {
		h.tick(100 * time.Millisecond)
		h.update(mario, x, 0, 60)
	}
	if p := h.penalties("guid-mario")[0]; p.Status != store.StatusPending {
		t.Fatalf("teleport served the penalty: %s", p.Status)
	}
}

func TestDriveThroughConvertedNearTheEnd(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 10)
	for i := 0; i < 8; i++ {
		h.lapDone(mario, 0)
	}
	out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"}))
	if !strings.Contains(out, "20s time penalty (drive-through converted)") {
		t.Fatalf("expected conversion:\n%s", out)
	}
}

func TestPendingAtRaceEndBecomesTime(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 0) // timed race
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario sg10"})
	h.ev(acudp.EndSession{ResultsFile: "x.json"})
	r := h.st.reports[0].(Report)
	if r.TimeByGUID["guid-mario"] != 30 {
		t.Fatalf("want 10+20=30s, got %v", r.TimeByGUID)
	}
}

func TestUnservedDSQAndKick(t *testing.T) {
	cfg := testConfig()
	cfg.Penalties.UnservedAction = "kick"
	h := newHarness(t, cfg, acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	var out string
	for i := 0; i < 4; i++ {
		out += texts(h.lapDone(mario, 0))
	}
	if !strings.Contains(out, "disqualification") || !strings.Contains(out, "[kick 1]") {
		t.Fatalf("expected DSQ + kick:\n%s", out)
	}
	if r := h.e.BuildReport(h.now); len(r.Disqualified) != 1 {
		t.Fatalf("report: %+v", r.Disqualified)
	}
}

func TestAdminCommands(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	if out := texts(h.ev(acudp.Chat{CarID: mario, Message: "!nps pen luca 5s"})); !strings.Contains(out, "admin commands only") {
		t.Fatalf("non-admin was allowed:\n%s", out)
	}
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen luca 10s Unsafe rejoin"})
	ps := h.penalties("guid-luca")
	if len(ps) != 1 || ps[0].Seconds != 10 || ps[0].Reason != "Unsafe rejoin" {
		t.Fatalf("manual penalty wrong: %+v", ps)
	}
	out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps revoke 1"}))
	if !strings.Contains(out, "REVOKED") || ps[0].Status != store.StatusRevoked {
		t.Fatalf("revoke failed:\n%s", out)
	}
	if r := h.e.BuildReport(h.now); r.TimeByGUID["guid-luca"] != 0 {
		t.Fatal("revoked penalty still counted")
	}
	if out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps pen a 5s"})); !strings.Contains(out, "more than one driver") {
		t.Fatalf("ambiguous name accepted:\n%s", out)
	}
	if out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps pen luca 5x"})); !strings.Contains(out, "unknown penalty") {
		t.Fatalf("bad spec accepted:\n%s", out)
	}
}

func TestResumeAfterRestart(t *testing.T) {
	h := newHarness(t, testConfig(), acudp.SessionRace, 30)
	h.lapDone(mario, 2)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen luca dt"})

	// NPS crashes and restarts five minutes later; acServer kept running.
	h.tick(5 * time.Minute)
	e2 := New(testConfig(), h.st, nil, nil)
	e2.Handle(acudp.SessionInfo{New: false, Track: "test_track", Name: "Race", Type: acudp.SessionRace, Laps: 30}, h.now)
	acts := e2.Handle(acudp.CarUpdate{CarID: mario}, h.now)
	if len(acts) != 1 {
		t.Fatalf("unknown car should trigger a car info request, got %v", acts)
	}
	e2.Handle(acudp.CarInfo{CarID: mario, IsConnected: true, DriverName: "Mario Rossi", DriverGUID: "guid-mario", CarModel: "gt3_car"}, h.now)
	if d := e2.State().Drivers["guid-mario"]; d == nil || d.Strikes != 2 {
		t.Fatalf("strikes not restored: %+v", d)
	}
	if len(e2.State().Penalties) != 1 || e2.State().Penalties[0].Status != store.StatusPending {
		t.Fatal("pending penalty not restored")
	}

	// A saved state that is too old, or from another session, is ignored.
	h.tick(2 * time.Hour)
	e3 := New(testConfig(), h.st, nil, nil)
	e3.Handle(acudp.SessionInfo{Track: "test_track", Name: "Race", Type: acudp.SessionRace}, h.now)
	if len(e3.State().Penalties) != 0 {
		t.Fatal("stale state restored")
	}
}

func TestRecordPitLane(t *testing.T) {
	cfg := testConfig()
	cfg.Tracks = map[string]config.TrackData{}
	var saved map[string]config.TrackData
	h := &harness{t: t, st: &memStore{}, now: time.Now(), lap: map[byte]uint16{}}
	h.e = New(cfg, h.st, nil, func(m map[string]config.TrackData) error { saved = m; return nil })
	h.ev(acudp.SessionInfo{New: true, Track: "new_track", Name: "Practice", Type: acudp.SessionPractice})
	h.ev(acudp.Connection{DriverName: "Steward", DriverGUID: "guid-admin", CarID: admin})

	h.update(admin, 0, 0, 40)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pit start"})
	for x := 0.0; x <= 150; x += 1 {
		h.tick(100 * time.Millisecond)
		h.update(admin, x, x*0.1, 40) // slightly curved pit lane
	}
	out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps pit stop 5 10"}))
	if !strings.Contains(out, "pit lane saved for new_track") {
		t.Fatalf("not saved:\n%s", out)
	}
	poly := geo.Polygon(saved["new_track"].PitLane)
	if !poly.Contains(75, 7.5) || poly.Contains(75, 40) || poly.Contains(-30, 0) {
		t.Fatal("recorded polygon does not cover the pit lane correctly")
	}
}

func TestBufferPathWidths(t *testing.T) {
	path := [][2]float64{{0, 0}, {10, 0}, {20, 0}}
	poly := geo.Polygon(BufferPath(path, 2, 8))
	// One side is 2 m wide, the other 8 m.
	a, b := poly.Contains(10, 5), poly.Contains(10, -5)
	if a == b {
		t.Fatalf("widths not applied per side: +5=%v -5=%v", a, b)
	}
	if !poly.Contains(10, 1.5) || !poly.Contains(10, -1.5) {
		t.Fatal("centre strip missing")
	}
}

// ---------- pit status reported by the game (NPS CSP script) ----------

func gameConfig() config.Config {
	cfg := testConfig()
	cfg.PitLane.Source = "game"
	cfg.Tracks = map[string]config.TrackData{"historic_track": {SpeedLimit: new(bool)}}
	return cfg
}

func (h *harness) client(id byte, msg string) []any {
	return h.ev(acudp.Chat{CarID: id, Message: "@nps tok " + msg})
}

// gamePass drives along the main straight while the game reports pit in/out.
func (h *harness) gamePass(id byte, kmh float64, stop, length time.Duration) []any {
	var out []any
	step := 100 * time.Millisecond
	x := 0.0
	drive := func(d time.Duration, speed float64) {
		for t := time.Duration(0); t < d; t += step {
			x += speed / 3.6 * step.Seconds()
			out = append(out, h.update(id, x, 0, speed)...)
			h.tick(step)
		}
	}
	drive(5*time.Second, 150)
	out = append(out, h.client(id, "pit 1")...)
	drive(length/2, kmh)
	drive(stop, 0)
	drive(length/2, kmh)
	out = append(out, h.client(id, "pit 0")...)
	drive(2*time.Second, 150)
	return out
}

func TestGamePitReportsServeDriveThrough(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.client(mario, "hello 1")
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	out := texts(h.gamePass(mario, 78, 0, 12*time.Second))
	if !strings.Contains(out, "SERVED: drive-through") {
		t.Fatalf("not served:\n%s", out)
	}
}

func TestGamePitSpeeding(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	out := texts(h.gamePass(mario, 90, 0, 12*time.Second))
	if !strings.Contains(out, "Pit lane speeding (90 km/h") {
		t.Fatalf("speeding not detected:\n%s", out)
	}
}

func TestFakePitReportsCannotServe(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	// Wrong token: ignored completely.
	h.ev(acudp.Chat{CarID: mario, Message: "@nps guess pit 1"})
	h.ev(acudp.Chat{CarID: mario, Message: "@nps guess pit 0"})
	// Right token, but "in the pits" at full racing speed.
	h.gamePass(mario, 250, 0, 12*time.Second)
	// Right token, but far too short.
	h.gamePass(mario, 70, 0, 2*time.Second)
	if p := h.penalties("guid-mario")[0]; p.Status != store.StatusPending {
		t.Fatalf("fake pass served the penalty: %s", p.Status)
	}
}

func TestHeartbeatResyncDoesNotServe(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	h.update(mario, 0, 0, 60)
	h.tick(10 * time.Second)
	h.client(mario, "st 1") // NPS missed the pit entry
	h.tick(10 * time.Second)
	h.update(mario, 10, 0, 60)
	h.client(mario, "pit 0")
	if p := h.penalties("guid-mario")[0]; p.Status != store.StatusPending {
		t.Fatal("a resynced pass must not serve a penalty")
	}
}

func TestTeleportNearPitReportDoesNotServe(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen mario dt"})
	h.update(mario, 5000, 0, 200)
	h.tick(100 * time.Millisecond)
	h.update(mario, 0, 0, 0) // back to pits
	h.client(mario, "pit 1")
	for i := 0; i < 100; i++ {
		h.tick(100 * time.Millisecond)
		h.update(mario, float64(i), 0, 60)
	}
	h.client(mario, "pit 0")
	if p := h.penalties("guid-mario")[0]; p.Status != store.StatusPending {
		t.Fatal("back-to-pits served a drive-through")
	}
}

func TestNoSpeedLimitAtHistoricTrack(t *testing.T) {
	h := &harness{t: t, st: &memStore{}, now: time.Now(), lap: map[byte]uint16{}}
	h.e = New(gameConfig(), h.st, nil, nil)
	h.ev(acudp.SessionInfo{New: true, Track: "historic_track", Name: "Race", Type: acudp.SessionRace, Laps: 20})
	h.ev(acudp.Connection{DriverName: "Mario Rossi", DriverGUID: "guid-mario", CarID: mario})
	out := texts(h.ev(acudp.ClientLoaded{CarID: mario}))
	if !strings.Contains(out, "No pit lane speed limit") {
		t.Fatalf("welcome should say there is no limit:\n%s", out)
	}
	h.gamePass(mario, 200, 0, 8*time.Second)
	if n := len(h.penalties("guid-mario")); n != 0 {
		t.Fatalf("speeding penalised at a track without a limit: %d", n)
	}
}

func TestLimitCommand(t *testing.T) {
	var saved map[string]config.TrackData
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.e.saveTracks = func(m map[string]config.TrackData) error { saved = m; return nil }
	out := texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps limit off"}))
	if !strings.Contains(out, "No pit lane speed limit") || saved["test_track"].SpeedLimit == nil {
		t.Fatalf("limit off failed:\n%s %+v", out, saved)
	}
	h.gamePass(mario, 150, 0, 8*time.Second)
	if n := len(h.penalties("guid-mario")); n != 0 {
		t.Fatal("speeding penalised with the limit off")
	}
	out = texts(h.ev(acudp.Chat{CarID: admin, Message: "!nps limit 60"}))
	if !strings.Contains(out, "60 km/h") {
		t.Fatalf("limit 60 failed:\n%s", out)
	}
	out = texts(h.gamePass(mario, 70, 0, 8*time.Second))
	if !strings.Contains(out, "limit 60") {
		t.Fatalf("new limit not applied:\n%s", out)
	}
}

func TestMissingClientWarning(t *testing.T) {
	cfg := gameConfig()
	cfg.Client.KickIfMissing = true
	h := newHarness(t, cfg, acudp.SessionRace, 30)
	h.ev(acudp.ClientLoaded{CarID: mario})
	h.ev(acudp.ClientLoaded{CarID: luca})
	h.client(luca, "hello 1")
	h.tick(61 * time.Second)
	out := texts(h.update(mario, 0, 0, 100))
	if !strings.Contains(out, "NPS script not detected") || !strings.Contains(out, "[kick 1]") {
		t.Fatalf("missing script not handled:\n%s", out)
	}
	if out := texts(h.update(luca, 0, 0, 100)); out != "" {
		t.Fatalf("driver with the script was warned:\n%s", out)
	}
}
