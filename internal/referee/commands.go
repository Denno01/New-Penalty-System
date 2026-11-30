package referee

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/geo"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

// Chat commands for admins/stewards. Everything starts with "!nps".
const helpText = "!nps pen <car> <warn|5s|dt|sg10> [reason] | !nps revoke <id> | !nps list | !nps strikes <car> <n> | !nps limit on|off|<kmh> | !nps pit start|stop [left] [right]|cancel|test"

func (e *Engine) isAdmin(guid string) bool {
	for _, a := range e.cfg.Admins {
		if a == guid {
			return true
		}
	}
	return false
}

func (e *Engine) onChat(v acudp.Chat, now time.Time) []any {
	msg := strings.TrimSpace(v.Message)
	if !strings.HasPrefix(strings.ToLower(msg), "!nps") {
		return nil
	}
	c := e.cars[v.CarID]
	if c == nil || !e.isAdmin(c.guid) {
		return []any{ChatTo{v.CarID, "NPS: admin commands only."}}
	}
	if e.st == nil {
		return []any{ChatTo{v.CarID, "NPS: no session yet."}}
	}
	args := strings.Fields(msg)[1:]
	if len(args) == 0 {
		return []any{ChatTo{v.CarID, helpText}}
	}
	reply := func(f string, a ...any) []any { return []any{ChatTo{v.CarID, fmt.Sprintf(f, a...)}} }

	switch strings.ToLower(args[0]) {
	case "pen", "penalty":
		if len(args) < 3 {
			return reply("Usage: !nps pen <car id or name> <warn|5s|dt|sg10> [reason]")
		}
		target, err := e.findCar(args[1])
		if err != nil {
			return reply("NPS: %v", err)
		}
		spec, err := parseSpec(args[2])
		if err != nil {
			return reply("NPS: %v", err)
		}
		reason := "Steward decision"
		if len(args) > 3 {
			reason = strings.Join(args[3:], " ")
		}
		return e.issue(target, spec, reason, now)

	case "revoke":
		if len(args) < 2 {
			return reply("Usage: !nps revoke <penalty id>")
		}
		id, _ := strconv.Atoi(strings.TrimPrefix(args[1], "#"))
		p := e.penaltyByID(id)
		if p == nil {
			return reply("NPS: no penalty #%s", args[1])
		}
		if p.Status == store.StatusRevoked {
			return reply("NPS: #%d is already revoked", id)
		}
		p.Status = store.StatusRevoked
		p.ResolvedAt = now
		p.Note = strings.TrimSpace(p.Note + " revoked by " + c.name)
		e.dirty = true
		e.touch(p.GUID)
		e.touchPen(p.ID)
		return []any{e.rc("revoked", p, "REVOKED: "+typeName(p), fmt.Sprintf("Penalty #%d", p.ID))}

	case "list":
		var out []any
		ps := e.st.Penalties
		if len(ps) > 6 {
			ps = ps[len(ps)-6:]
		}
		for _, p := range ps {
			out = append(out, ChatTo{v.CarID, fmt.Sprintf("#%d %s: %s [%s] %s", p.ID, p.Driver, typeName(p), p.Status, p.Reason)})
		}
		if len(out) == 0 {
			return reply("NPS: no penalties this session.")
		}
		return out

	case "pit":
		return e.pitCommand(c, args[1:], now)

	case "limit":
		return e.limitCommand(c, args[1:])

	case "strikes":
		if len(args) < 3 {
			return reply("Usage: !nps strikes <car> <n>")
		}
		target, err := e.findCar(args[1])
		if err != nil {
			return reply("NPS: %v", err)
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 0 || n >= e.cfg.TrackLimits.Strikes {
			return reply("NPS: strikes must be 0 to %d", e.cfg.TrackLimits.Strikes-1)
		}
		e.driver(target.guid).Strikes = n
		e.dirty = true
		e.touch(target.guid)
		e.log.Info("strikes set by steward", "driver", target.name, "strikes", n, "by", c.name)
		return append(reply("NPS: %s now has %d/%d strikes.", target.name, n, e.cfg.TrackLimits.Strikes),
			msgTo(target.id, "info", fmt.Sprintf("Race control set your track limit strikes to %d/%d.", n, e.cfg.TrackLimits.Strikes)))
	}
	return reply(helpText)
}

func (e *Engine) findCar(s string) (*car, error) {
	if id, err := strconv.Atoi(s); err == nil {
		if c := e.cars[byte(id)]; c != nil && c.guid != "" && id >= 0 && id < 256 {
			return c, nil
		}
		return nil, fmt.Errorf("no driver in car %d", id)
	}
	var found *car
	for _, c := range e.cars {
		if c.guid != "" && strings.Contains(strings.ToLower(c.name), strings.ToLower(s)) {
			if found != nil {
				return nil, fmt.Errorf("%q matches more than one driver, use the car id", s)
			}
			found = c
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no driver matching %q", s)
	}
	return found, nil
}

var specRe = regexp.MustCompile(`^(?i)(warn|warning|dt|sg(\d+)|(\d+)s)$`)

// parseSpec reads shorthand like "5s", "dt", "sg10", "warn".
func parseSpec(s string) (config.PenaltySpec, error) {
	m := specRe.FindStringSubmatch(s)
	if m == nil {
		return config.PenaltySpec{}, fmt.Errorf("unknown penalty %q (use warn, 5s, dt, sg10)", s)
	}
	switch {
	case strings.HasPrefix(strings.ToLower(m[1]), "warn"):
		return config.PenaltySpec{Type: store.TypeWarning}, nil
	case strings.EqualFold(m[1], "dt"):
		return config.PenaltySpec{Type: store.TypeDriveThrough}, nil
	case m[2] != "":
		n, _ := strconv.Atoi(m[2])
		return config.PenaltySpec{Type: store.TypeStopGo, Seconds: n}, nil
	default:
		n, _ := strconv.Atoi(m[3])
		return config.PenaltySpec{Type: store.TypeTime, Seconds: n}, nil
	}
}

// ---------- pit lane recording ----------
//
// An admin drives slowly down the middle of the pit lane:
//   !nps pit start   at the pit entry line
//   !nps pit stop    at the pit exit line (optionally: !nps pit stop 6 12
//                    for 6 m on the left and 12 m on the right, to cover
//                    the garage side)
// NPS turns the driven path into a polygon and saves it for this track.

const (
	recordSpacing    = 3.0 // metres between recorded points
	defaultHalfWidth = 6.0
)

func (e *Engine) recordPoint(c *car, pos acudp.Vec3) {
	pts, ok := e.recording[c.id]
	if !ok {
		return
	}
	x, z := float64(pos.X), float64(pos.Z)
	if n := len(pts); n == 0 || geo.Dist2D(pts[n-1][0], pts[n-1][1], x, z) >= recordSpacing {
		e.recording[c.id] = append(pts, [2]float64{x, z})
	}
}

func (e *Engine) pitCommand(c *car, args []string, now time.Time) []any {
	reply := func(f string, a ...any) []any { return []any{ChatTo{c.id, fmt.Sprintf(f, a...)}} }
	if len(args) == 0 {
		return reply("Usage: !nps pit start | stop [left m] [right m] | cancel | test")
	}
	switch strings.ToLower(args[0]) {
	case "start":
		e.recording[c.id] = nil
		if c.hasLast {
			e.recordPoint(c, c.lastPos)
		}
		return reply("NPS: recording pit lane. Drive down the middle of the pit lane, then type !nps pit stop at the exit line.")
	case "cancel":
		delete(e.recording, c.id)
		return reply("NPS: recording cancelled.")
	case "test":
		e.pitDebug = toggle(e.pitDebug, c.id)
		if e.pitDebug[c.id] {
			return reply("NPS: you will now get PIT IN / PIT OUT messages.")
		}
		return reply("NPS: pit messages off.")
	case "stop", "save":
		pts, ok := e.recording[c.id]
		if !ok {
			return reply("NPS: not recording. Use !nps pit start first.")
		}
		if c.hasLast {
			e.recordPoint(c, c.lastPos)
			pts = e.recording[c.id]
		}
		left, right := defaultHalfWidth, defaultHalfWidth
		if len(args) > 1 {
			if f, err := strconv.ParseFloat(args[1], 64); err == nil && f > 0 {
				left, right = f, f
			}
		}
		if len(args) > 2 {
			if f, err := strconv.ParseFloat(args[2], 64); err == nil && f > 0 {
				right = f
			}
		}
		poly := BufferPath(pts, left, right)
		if len(poly) < 3 {
			return reply("NPS: path too short (%d points). Drive the whole pit lane and try again.", len(pts))
		}
		delete(e.recording, c.id)
		key := config.TrackKey(e.st.Session.Track, e.st.Session.TrackConfig)
		td := e.cfg.Tracks[key]
		td.PitLane = poly
		e.cfg.Tracks[key] = td
		e.pit = geo.Polygon(poly)
		if e.saveTracks != nil {
			if err := e.saveTracks(e.cfg.Tracks); err != nil {
				e.log.Error("saving tracks failed", "err", err)
				return reply("NPS: pit lane active for now, but saving it failed: %v", err)
			}
		}
		e.log.Info("pit lane recorded", "track", key, "points", len(pts), "left_m", left, "right_m", right)
		return reply("NPS: pit lane saved for %s (%d points, %.0fm left / %.0fm right). Try !nps pit test.", key, len(pts), left, right)
	}
	return reply("Usage: !nps pit start | stop [left m] [right m] | cancel | test")
}

func toggle(m map[byte]bool, id byte) map[byte]bool {
	if m == nil {
		m = map[byte]bool{}
	}
	m[id] = !m[id]
	return m
}

// BufferPath turns a driven centre line into a polygon by offsetting it
// `left` metres to the driver's left and `right` metres to the right.
func BufferPath(pts [][2]float64, left, right float64) [][2]float64 {
	if len(pts) < 2 {
		return nil
	}
	n := len(pts)
	ls := make([][2]float64, n)
	rs := make([][2]float64, n)
	for i := range pts {
		a, b := pts[max(i-1, 0)], pts[min(i+1, n-1)]
		dx, dz := b[0]-a[0], b[1]-a[1]
		l := math.Hypot(dx, dz)
		if l == 0 {
			dx, dz, l = 1, 0, 1
		}
		// Unit normal to the direction of travel. Which side counts as
		// "left" depends on the track's world orientation; if the garages
		// are not covered after recording, swap the two widths.
		nx, nz := dz/l, -dx/l
		ls[i] = [2]float64{pts[i][0] + nx*left, pts[i][1] + nz*left}
		rs[i] = [2]float64{pts[i][0] - nx*right, pts[i][1] - nz*right}
	}
	poly := append([][2]float64{}, ls...)
	for i := n - 1; i >= 0; i-- {
		poly = append(poly, rs[i])
	}
	return poly
}

// limitCommand turns the pit speed limit on/off for the current track, or
// sets its value, and saves it for future events at this track.
func (e *Engine) limitCommand(c *car, args []string) []any {
	reply := func(f string, a ...any) []any { return []any{ChatTo{c.id, fmt.Sprintf(f, a...)}} }
	key := config.TrackKey(e.st.Session.Track, e.st.Session.TrackConfig)
	if len(args) == 0 {
		if e.limitOn {
			return reply("NPS: pit speed limit at %s is ON, %.0f km/h.", key, e.limitKmh)
		}
		return reply("NPS: pit speed limit at %s is OFF.", key)
	}
	td := e.cfg.Track(e.st.Session.Track, e.st.Session.TrackConfig)
	switch a := strings.ToLower(args[0]); a {
	case "off":
		off := false
		td.SpeedLimit = &off
	case "on":
		td.SpeedLimit = nil
	default:
		kmh, err := strconv.ParseFloat(a, 64)
		if err != nil || kmh < 20 || kmh > 300 {
			return reply("Usage: !nps limit on | off | <km/h>")
		}
		td.SpeedLimit, td.SpeedLimitKmh = nil, kmh
	}
	e.cfg.Tracks[key] = td
	e.limitOn, e.limitKmh = e.cfg.PitSpeedLimit(e.st.Session.Track, e.st.Session.TrackConfig)
	if e.saveTracks != nil {
		if err := e.saveTracks(e.cfg.Tracks); err != nil {
			e.log.Error("saving tracks failed", "err", err)
		}
	}
	e.log.Info("pit speed limit changed", "track", key, "on", e.limitOn, "kmh", e.limitKmh, "by", c.name)
	if e.limitOn {
		e.ui.all = true
		return []any{rcInfo(fmt.Sprintf("Pit lane speed limit: %.0f km/h", e.limitKmh))}
	}
	e.ui.all = true
	return []any{rcInfo("No pit lane speed limit at this track")}
}
