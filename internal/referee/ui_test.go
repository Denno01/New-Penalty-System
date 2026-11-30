package referee

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
)

// linesTo returns the protocol lines one car would receive.
func linesTo(acts []any, id byte) []string {
	var out []string
	for _, a := range acts {
		switch v := a.(type) {
		case ChatTo:
			if v.CarID == id {
				out = append(out, v.Text)
			}
		case Broadcast:
			out = append(out, v.Text)
		}
	}
	return out
}

func has(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

func TestHelloDumpDriverVsSteward(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.lapDone(luca, 1)
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen luca 5s Unsafe rejoin"})

	drv := linesTo(h.client(mario, "hello 1"), mario)
	for _, want := range []string{"#nps reset", "#nps cls|GT3||gt3_car", "#nps tag|2|+5s", "#nps me|0|3||0|0|80|0"} {
		if !has(drv, want) {
			t.Errorf("driver dump missing %q:\n%s", want, strings.Join(drv, "\n"))
		}
	}
	if has(drv, "#nps sd|") || has(drv, "#nps sp|") {
		t.Fatal("a driver received steward data")
	}

	st := linesTo(h.client(admin, "hello 1"), admin)
	for _, want := range []string{"#nps me|0|3||0|0|80|1", "#nps sd|2|1||5|0|0|0", "#nps sp|1|2|Luca Bianchi|5s time penalty|applied|Unsafe rejoin"} {
		if !has(st, want) {
			t.Errorf("steward dump missing %q:\n%s", want, strings.Join(st, "\n"))
		}
	}
}

func TestUpdatesGoToTheRightPeople(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.client(mario, "hello 1")
	h.client(luca, "hello 1")
	h.client(admin, "hello 1")

	acts := h.lapDone(mario, 1)
	if l := linesTo(acts, mario); !has(l, "#nps me|1|3|") || !has(l, "#nps msg|warn|TRACK LIMITS: strike 1/3") {
		t.Fatalf("mario's update:\n%s", strings.Join(l, "\n"))
	}
	if l := linesTo(acts, luca); has(l, "#nps me|") || has(l, "#nps sd|") {
		t.Fatalf("luca got mario's private data:\n%s", strings.Join(l, "\n"))
	}
	if l := linesTo(acts, admin); !has(l, "#nps sd|1|1|") {
		t.Fatalf("steward not updated:\n%s", strings.Join(l, "\n"))
	}
	acts = h.lapDone(mario, 1)
	if l := linesTo(acts, mario); !has(l, "#nps msg|bw|BLACK & WHITE FLAG") {
		t.Fatalf("black & white flag message missing:\n%s", strings.Join(l, "\n"))
	}
}

func TestStewardPanelCommands(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.client(admin, "hello 1")
	h.client(mario, "hello 1")

	out := texts(h.client(mario, "do pen 2 dt"))
	if !strings.Contains(out, "admin commands only") || len(h.penalties("guid-luca")) != 0 {
		t.Fatalf("a driver used the steward panel:\n%s", out)
	}
	acts := h.client(admin, "do pen 2 sg10 Causing a collision")
	if ps := h.penalties("guid-luca"); len(ps) != 1 || ps[0].Seconds != 10 {
		t.Fatal("steward penalty not given")
	}
	if l := linesTo(acts, admin); !has(l, "#nps sp|1|2|Luca Bianchi|10s stop-and-go|pending|Causing a collision") {
		t.Fatalf("steward decision row missing:\n%s", strings.Join(l, "\n"))
	}
	h.lapDone(mario, 2)
	out = texts(h.client(admin, "do strikes 1 0"))
	if d := h.e.State().Drivers["guid-mario"]; d.Strikes != 0 || !strings.Contains(out, "set your track limit strikes to 0/3") {
		t.Fatalf("strikes not reset: %d\n%s", d.Strikes, out)
	}
	if out := texts(h.client(admin, "do strikes 1 3")); !strings.Contains(out, "strikes must be 0 to 2") {
		t.Fatalf("invalid strikes accepted:\n%s", out)
	}
}

func TestProtocolLinesStayShortAndSafe(t *testing.T) {
	cfg := gameConfig()
	var models []string
	for i := 0; i < 60; i++ {
		models = append(models, fmt.Sprintf("some_long_mod_car_name_%02d", i))
	}
	cfg.Classes = []config.Class{{Name: "GT3", Color: "#C62828", Cars: models}}
	h := newHarness(t, cfg, acudp.SessionRace, 30)
	lines := h.e.classLines()
	if len(lines) < 2 {
		t.Fatal("long class should be split")
	}
	n := 0
	for _, l := range lines {
		if len([]rune(l)) > 255 {
			t.Fatalf("line too long (%d)", len([]rune(l)))
		}
		n += strings.Count(l, "some_long")
	}
	if n != 60 {
		t.Fatalf("lost models: %d", n)
	}
	h.ev(acudp.Chat{CarID: admin, Message: "!nps pen luca 5s reason|with|pipes " + strings.Repeat("x", 300)})
	for _, a := range h.out {
		if b, ok := a.(Broadcast); ok && strings.HasPrefix(b.Text, "#nps rc|") {
			if strings.Count(b.Text, "|") != 6 || len([]rune(b.Text)) > 255 {
				t.Fatalf("bad rc line: %q", b.Text)
			}
		}
	}
}

func TestNewSessionResetsClients(t *testing.T) {
	h := newHarness(t, gameConfig(), acudp.SessionRace, 30)
	h.client(mario, "hello 1")
	acts := h.ev(acudp.SessionInfo{New: true, Track: "test_track", Name: "Race 2", Type: acudp.SessionRace, Laps: 30})
	l := linesTo(acts, mario)
	if !has(l, "#nps reset") || !has(l, "#nps cls|GT3") || !has(l, "#nps me|0|3|") {
		t.Fatalf("new session not pushed:\n%s", strings.Join(l, "\n"))
	}
}
