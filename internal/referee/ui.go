package referee

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Denno01/New-Penalty-System/internal/store"
)

// Messages for the NPS CSP script (the in-game UI).
//
// Every line starts with "#nps " and has fields separated by "|". The script
// hides these lines from the chat and turns them into UI. acServer chat lines
// are limited to 255 characters, so every line stays short.
//
//   #nps reset                                          new session: forget everything
//   #nps rc|<kind>|<car>|<driver>|<class>|<decision>|<reason>
//                       race control banner; kind = pen, served, unserved, revoked, info
//   #nps msg|<kind>|<text>                              private message; kind = info, warn, bw, ok
//   #nps me|<strikes>|<max>|<pending>|<time>|<dsq>|<limit kmh, 0 = none>|<steward 0/1>
//                       pending = "dt:12;sg10:14" (penalty : serve by end of lap)
//   #nps tag|<car>|<text>                               timing tower badge, e.g. "+5s DT"
//   #nps cls|<name>|<RRGGBB>|<model,model,...>          class definition (may repeat)
//   #nps sd|<car>|<strikes>|<pending>|<time>|<dsq>|<in pit>|<script ok>   steward: driver row
//   #nps sp|<id>|<car>|<driver>|<decision>|<status>|<reason>             steward: decision row
//
// <car> is the car's session ID (acServer car ID), or "-" if not connected.

const uiPrefix = "#nps "

type uiState struct {
	guids map[string]bool // drivers whose UI data changed
	pits  map[string]bool // drivers whose pit status changed (stewards only)
	pens  map[int]bool    // penalties stewards must be told about
	all   bool            // resend everything (new session, limit change)
	reset bool            // tell clients to forget their cached data first
}

func (e *Engine) touch(guid string) {
	if e.ui.guids == nil {
		e.ui.guids = map[string]bool{}
	}
	e.ui.guids[guid] = true
}

func (e *Engine) touchPit(guid string) {
	if e.ui.pits == nil {
		e.ui.pits = map[string]bool{}
	}
	e.ui.pits[guid] = true
}

func (e *Engine) touchPen(id int) {
	if e.ui.pens == nil {
		e.ui.pens = map[int]bool{}
	}
	e.ui.pens[id] = true
}

// field makes a value safe to put in a "|" separated line.
func field(s string, max int) string {
	s = strings.NewReplacer("|", "/", "\n", " ", "\r", " ").Replace(s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

func line(parts ...string) string { return uiPrefix + strings.Join(parts, "|") }

func msgTo(id byte, kind, text string) ChatTo {
	return ChatTo{id, line("msg", kind, field(text, 200))}
}

func rcInfo(text string) Broadcast {
	return Broadcast{line("rc", "info", "-", "", "", field(text, 120), "")}
}

func (e *Engine) rc(kind string, p *store.Penalty, decision, reason string) Broadcast {
	return Broadcast{line("rc", kind, e.sidOf(p.GUID), field(p.Driver, 40), field(p.Class, 12),
		field(decision, 60), field(reason, 80))}
}

func (e *Engine) carByGUID(guid string) *car {
	for _, c := range e.cars {
		if c.guid == guid {
			return c
		}
	}
	return nil
}

func (e *Engine) sidOf(guid string) string {
	if c := e.carByGUID(guid); c != nil {
		return strconv.Itoa(int(c.id))
	}
	return "-"
}

// sortedCars returns connected cars in car ID order, so output is stable.
func (e *Engine) sortedCars() []*car {
	var cs []*car
	for _, c := range e.cars {
		if c.guid != "" {
			cs = append(cs, c)
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].id < cs[j].id })
	return cs
}

func (e *Engine) stewards() []*car {
	var out []*car
	for _, c := range e.sortedCars() {
		if c.clientSeen && e.isAdmin(c.guid) {
			out = append(out, c)
		}
	}
	return out
}

// summary of a driver's decisions: pending list, applied seconds, DSQ.
func (e *Engine) summary(guid string) (pending string, seconds int, dsq bool) {
	var codes []string
	for _, p := range e.st.Penalties {
		if p.GUID != guid {
			continue
		}
		switch {
		case p.Status == store.StatusPending:
			code := "dt"
			if p.Type == store.TypeStopGo {
				code = fmt.Sprintf("sg%d", p.Seconds)
			}
			codes = append(codes, fmt.Sprintf("%s:%d", code, p.ServeByLap))
		case p.Status == store.StatusApplied && p.Type == store.TypeTime:
			seconds += p.Seconds
		case p.Status == store.StatusApplied && p.Type == store.TypeDSQ:
			dsq = true
		}
	}
	return strings.Join(codes, ";"), seconds, dsq
}

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (e *Engine) meLine(c *car) string {
	pending, secs, dsq := e.summary(c.guid)
	strikes := 0
	if d := e.st.Drivers[c.guid]; d != nil {
		strikes = d.Strikes
	}
	limit := 0.0
	if e.cfg.PitLane.Enabled && e.limitOn {
		limit = e.limitKmh
	}
	return line("me", strconv.Itoa(strikes), strconv.Itoa(e.cfg.TrackLimits.Strikes), pending,
		strconv.Itoa(secs), b01(dsq), strconv.FormatFloat(limit, 'f', 0, 64), b01(e.isAdmin(c.guid)))
}

// tagText is the timing tower badge, e.g. "+5s DT".
func (e *Engine) tagText(guid string) string {
	pending, secs, dsq := e.summary(guid)
	if dsq {
		return "DSQ"
	}
	var parts []string
	if secs > 0 {
		parts = append(parts, fmt.Sprintf("+%ds", secs))
	}
	for _, p := range strings.Split(pending, ";") {
		if code, _, ok := strings.Cut(p, ":"); ok {
			parts = append(parts, strings.ToUpper(code))
		}
	}
	return strings.Join(parts, " ")
}

func (e *Engine) tagLine(c *car) string {
	return line("tag", strconv.Itoa(int(c.id)), e.tagText(c.guid))
}

func (e *Engine) stewardDriverLine(c *car) string {
	pending, secs, dsq := e.summary(c.guid)
	strikes := 0
	if d := e.st.Drivers[c.guid]; d != nil {
		strikes = d.Strikes
	}
	return line("sd", strconv.Itoa(int(c.id)), strconv.Itoa(strikes), pending, strconv.Itoa(secs),
		b01(dsq), b01(c.inPit), b01(c.clientSeen))
}

func (e *Engine) stewardPenaltyLine(p *store.Penalty) string {
	return line("sp", strconv.Itoa(p.ID), e.sidOf(p.GUID), field(p.Driver, 32), field(decisionText(p), 48),
		p.Status, field(p.Reason, 60))
}

// classLines describes the classes, split so each line fits in 255 chars.
func (e *Engine) classLines() []string {
	var out []string
	for _, cl := range e.cfg.Classes {
		head := line("cls", field(cl.Name, 16), strings.TrimPrefix(cl.Color, "#"), "")
		cur := ""
		for _, m := range cl.Cars {
			if len(head)+len(cur)+len(m)+1 > 240 && cur != "" {
				out = append(out, head+cur)
				cur = ""
			}
			if cur != "" {
				cur += ","
			}
			cur += m
		}
		out = append(out, head+cur)
	}
	return out
}

// helloDump sends a freshly started script everything it needs.
func (e *Engine) helloDump(c *car) []any {
	out := []any{ChatTo{c.id, uiPrefix + "reset"}}
	for _, l := range e.classLines() {
		out = append(out, ChatTo{c.id, l})
	}
	for _, o := range e.sortedCars() {
		if t := e.tagText(o.guid); t != "" {
			out = append(out, ChatTo{c.id, e.tagLine(o)})
		}
	}
	out = append(out, ChatTo{c.id, e.meLine(c)})
	if e.isAdmin(c.guid) {
		out = append(out, e.stewardDump(c)...)
	}
	return out
}

func (e *Engine) stewardDump(s *car) []any {
	var out []any
	for _, o := range e.sortedCars() {
		out = append(out, ChatTo{s.id, e.stewardDriverLine(o)})
	}
	ps := e.st.Penalties
	if len(ps) > 20 {
		ps = ps[len(ps)-20:]
	}
	for _, p := range ps {
		out = append(out, ChatTo{s.id, e.stewardPenaltyLine(p)})
	}
	return out
}

// flushUI turns pending UI changes into messages.
func (e *Engine) flushUI() []any {
	if e.st == nil {
		return nil
	}
	var out []any
	if e.ui.reset {
		out = append(out, Broadcast{uiPrefix + "reset"})
		for _, l := range e.classLines() {
			out = append(out, Broadcast{l})
		}
	}
	if e.ui.all {
		for _, c := range e.sortedCars() {
			if c.clientSeen {
				out = append(out, ChatTo{c.id, e.meLine(c)})
			}
		}
		for _, s := range e.stewards() {
			out = append(out, e.stewardDump(s)...)
		}
	} else {
		guids := make([]string, 0, len(e.ui.guids))
		for g := range e.ui.guids {
			guids = append(guids, g)
		}
		sort.Strings(guids)
		stewards := e.stewards()
		for _, g := range guids {
			c := e.carByGUID(g)
			if c == nil {
				continue
			}
			if c.clientSeen {
				out = append(out, ChatTo{c.id, e.meLine(c)})
			}
			out = append(out, Broadcast{e.tagLine(c)})
			for _, s := range stewards {
				out = append(out, ChatTo{s.id, e.stewardDriverLine(c)})
			}
		}
		for g := range e.ui.pits {
			if c := e.carByGUID(g); c != nil && !e.ui.guids[g] {
				for _, s := range stewards {
					out = append(out, ChatTo{s.id, e.stewardDriverLine(c)})
				}
			}
		}
		ids := make([]int, 0, len(e.ui.pens))
		for id := range e.ui.pens {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			if p := e.penaltyByID(id); p != nil {
				for _, s := range stewards {
					out = append(out, ChatTo{s.id, e.stewardPenaltyLine(p)})
				}
			}
		}
	}
	e.ui = uiState{}
	return out
}
