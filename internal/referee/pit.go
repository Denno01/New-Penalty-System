package referee

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/geo"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

// pitPass tracks one trip through the pit lane.
type pitPass struct {
	start      time.Time
	valid      bool      // entered by driving in, not by teleporting
	stopStart  time.Time // zero when moving
	maxStop    time.Duration
	eligible   []int // pending penalty IDs issued before entering
	speedSince time.Time
	maxSpeed   float64 // highest speed over the limit (for the message)
	topSpeed   float64 // highest speed seen at all during the pass
	speeding   bool    // already penalised on this pass
}

// car is live, non-persisted information about one car slot.
type car struct {
	id           byte
	guid         string
	name         string
	model        string
	connected    bool
	hasLast      bool
	lastPos      acudp.Vec3
	lastTeleport time.Time
	inPit        bool
	pass         *pitPass
	loadedAt     time.Time
	clientSeen   bool
	clientWarned bool
}

// teleportWindow: a pit entry this close to a teleport is not a real entry.
const teleportWindow = 3 * time.Second

// minimum stop that spoils a drive-through
const driveThroughMaxStop = time.Second

// serveSpeedMargin: a "pit pass" faster than limit + this can't be real.
const serveSpeedMargin = 40.0

func (e *Engine) loadTrack(track, layout string) {
	key := config.TrackKey(track, layout)
	e.pit = geo.Polygon(e.cfg.Track(track, layout).PitLane)
	e.limitOn, e.limitKmh = e.cfg.PitSpeedLimit(track, layout)
	if !e.cfg.PitLane.Enabled {
		return
	}
	if !e.limitOn {
		e.log.Info("pit lane speed limit is OFF for this track", "track", key)
	}
	if e.cfg.PitLane.Source == "zone" && len(e.pit) == 0 {
		e.log.Warn("no pit lane recorded for this track: pit rules are off. Record one with !nps pit start", "track", key)
	}
}

func (e *Engine) onCarUpdate(v acudp.CarUpdate, now time.Time) []any {
	c := e.cars[v.CarID]
	if c == nil {
		// We missed the connection event (e.g. NPS restarted): ask who it is.
		e.cars[v.CarID] = &car{id: v.CarID}
		return []any{RequestCarInfo{v.CarID}}
	}
	if c.guid == "" || e.st == nil {
		return nil
	}
	teleport := c.hasLast && geo.Dist2D(float64(c.lastPos.X), float64(c.lastPos.Z),
		float64(v.Pos.X), float64(v.Pos.Z)) > e.cfg.PitLane.TeleportMeters
	if teleport {
		c.lastTeleport = now
	}
	defer func() { c.lastPos, c.hasLast = v.Pos, true }()
	e.recordPoint(c, v.Pos)

	out := e.checkClient(c, now)
	if !e.cfg.PitLane.Enabled {
		return out
	}
	if e.cfg.PitLane.Source == "zone" {
		if len(e.pit) == 0 {
			return out
		}
		inside := e.pit.Contains(float64(v.Pos.X), float64(v.Pos.Z))
		if inside != c.inPit {
			out = append(out, e.setPit(c, inside, !teleport && c.hasLast, now)...)
		}
	}
	if c.inPit && c.pass != nil {
		if teleport {
			c.pass.valid = false
		}
		out = append(out, e.trackInPit(c, v.SpeedKmh(), now)...)
	}
	return out
}

// setPit handles a car entering (in=true) or leaving the pit lane. driven is
// false when we know (or can't rule out) that the car teleported.
func (e *Engine) setPit(c *car, in, driven bool, now time.Time) []any {
	recentTeleport := !c.lastTeleport.IsZero() && now.Sub(c.lastTeleport) < teleportWindow
	var out []any
	if in {
		c.inPit = true
		e.touch(c.guid)
		pass := &pitPass{start: now, valid: driven && !recentTeleport}
		for _, p := range e.pendingFor(c.guid) {
			pass.eligible = append(pass.eligible, p.ID)
		}
		c.pass = pass
		if e.pitDebug[c.id] {
			out = append(out, ChatTo{c.id, fmt.Sprintf("PIT IN (valid=%v)", pass.valid)})
		}
		if pass.valid && len(pass.eligible) > 0 {
			if p := e.penaltyByID(pass.eligible[0]); p.Type == store.TypeStopGo {
				out = append(out, msgTo(c.id, "info", fmt.Sprintf("Stop-and-go: stop in your box for %ds. No work allowed.", p.Seconds)))
			} else {
				out = append(out, msgTo(c.id, "info", "Drive-through: do NOT stop in the pit lane."))
			}
		}
		return out
	}
	c.inPit = false
	e.touchPit(c.guid)
	if e.pitDebug[c.id] {
		out = append(out, ChatTo{c.id, "PIT OUT"})
	}
	if c.pass != nil && driven && !recentTeleport {
		out = append(out, e.finishPass(c, c.pass, now)...)
	}
	c.pass = nil
	return out
}

// trackInPit checks stops and speeding while a car is in the pit lane.
func (e *Engine) trackInPit(c *car, speed float64, now time.Time) []any {
	pass := c.pass
	if speed > pass.topSpeed {
		pass.topSpeed = speed
	}
	if speed < e.cfg.PitLane.StopSpeedKmh {
		if pass.stopStart.IsZero() {
			pass.stopStart = now
		}
		if d := now.Sub(pass.stopStart); d > pass.maxStop {
			pass.maxStop = d
		}
	} else {
		pass.stopStart = time.Time{}
	}
	pl := e.cfg.PitLane
	if !e.limitOn || speed <= e.limitKmh+pl.ToleranceKmh || !e.sessionIs(pl.Sessions) {
		pass.speedSince = time.Time{}
		return nil
	}
	if pass.speedSince.IsZero() {
		pass.speedSince = now
	}
	if speed > pass.maxSpeed {
		pass.maxSpeed = speed
	}
	if pass.speeding || now.Sub(pass.speedSince) < time.Duration(pl.SpeedingGraceMS)*time.Millisecond {
		return nil
	}
	pass.speeding = true
	return e.issue(c, pl.SpeedingPenalty,
		fmt.Sprintf("Pit lane speeding (%.0f km/h, limit %.0f)", pass.maxSpeed, e.limitKmh), now)
}

func (e *Engine) finishPass(c *car, pass *pitPass, now time.Time) []any {
	if !pass.valid {
		return nil
	}
	for _, id := range pass.eligible {
		p := e.penaltyByID(id)
		if p == nil || p.Status != store.StatusPending {
			continue
		}
		// Sanity checks against faked or impossible passes.
		if d := now.Sub(pass.start).Seconds(); d < e.cfg.PitLane.MinPassSeconds {
			e.log.Warn("pit pass too short to serve a penalty", "driver", c.name, "seconds", d)
			return nil
		}
		if e.limitOn && pass.topSpeed > e.limitKmh+serveSpeedMargin {
			e.log.Warn("pit pass too fast to serve a penalty", "driver", c.name, "top_kmh", pass.topSpeed)
			return nil
		}
		// Only the oldest pending penalty can be served on one pass.
		switch p.Type {
		case store.TypeDriveThrough:
			if pass.maxStop >= driveThroughMaxStop {
				return []any{msgTo(c.id, "warn", fmt.Sprintf("Drive-through NOT served: you stopped for %.1fs.", pass.maxStop.Seconds()))}
			}
		case store.TypeStopGo:
			need := time.Duration(p.Seconds) * time.Second
			if pass.maxStop < need {
				return []any{msgTo(c.id, "warn", fmt.Sprintf("Stop-and-go NOT served: stopped %.1fs of %ds.", pass.maxStop.Seconds(), p.Seconds))}
			}
		}
		p.Status = store.StatusServed
		p.ResolvedAt = now
		e.dirty = true
		e.log.Info("penalty served", "id", p.ID, "driver", p.Driver)
		e.touch(p.GUID)
		e.touchPen(p.ID)
		return []any{e.rc("served", p, "SERVED: "+typeName(p), "")}
	}
	return nil
}

// ---------- messages from the NPS CSP script ----------
//
// The script sends hidden chat lines:  @nps <token> <command> [args]
//   hello <version>  once when it starts
//   pit 1 | pit 0    when the game says the car entered / left the pit lane
//   st 1  | st 0     heartbeat every 30 s with the current pit status
//   do <command>     steward panel button, e.g. "do pen 3 dt Unsafe rejoin"

const clientPrefix = "@nps "

func isClientMessage(msg string) bool { return strings.HasPrefix(msg, clientPrefix) }

func (e *Engine) onClientMessage(v acudp.Chat, now time.Time) []any {
	f := strings.Fields(v.Message)
	if len(f) < 3 || f[1] != e.cfg.Client.Token || e.cfg.Client.Token == "" {
		e.log.Warn("ignored client message with a wrong token", "car", v.CarID)
		return nil
	}
	c := e.cars[v.CarID]
	if c == nil || c.guid == "" || e.st == nil {
		return nil
	}
	c.clientSeen = true
	cmd, arg := f[2], ""
	if len(f) > 3 {
		arg = f[3]
	}
	switch cmd {
	case "hello":
		e.log.Info("NPS script connected", "driver", c.name, "version", arg)
		return e.helloDump(c)
	case "do":
		// A button in the steward panel: run it as a chat command, with the
		// same admin check as typing it.
		return e.onChat(acudp.Chat{CarID: v.CarID, Message: "!nps " + strings.Join(f[3:], " ")}, now)
	case "pit", "st":
		if !e.cfg.PitLane.Enabled || e.cfg.PitLane.Source != "game" {
			return nil
		}
		in, err := strconv.ParseBool(arg)
		if err != nil || in == c.inPit {
			return nil
		}
		// A heartbeat that disagrees with us means we missed the change
		// (e.g. NPS restarted): resync, but the pass can't serve a penalty.
		driven := cmd == "pit" && c.hasLast
		return e.setPit(c, in, driven, now)
	}
	return nil
}

// checkClient warns about drivers whose NPS script never reported.
func (e *Engine) checkClient(c *car, now time.Time) []any {
	cl := e.cfg.Client
	if cl.MissingAfterSeconds <= 0 || c.clientSeen || c.clientWarned || c.loadedAt.IsZero() ||
		now.Sub(c.loadedAt) < time.Duration(cl.MissingAfterSeconds)*time.Second {
		return nil
	}
	c.clientWarned = true
	e.log.Warn("NPS script not running for driver", "driver", c.name, "car", c.id)
	out := []any{ChatTo{c.id, "NPS script not detected: make sure CSP is up to date and online scripts are allowed, then rejoin."}}
	if cl.KickIfMissing {
		out = append(out, Kick{c.id})
	}
	return out
}
