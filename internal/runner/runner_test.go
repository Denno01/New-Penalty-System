package runner

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/referee"
	"github.com/Denno01/New-Penalty-System/internal/store"
)

// TestEndToEnd runs NPS against a fake acServer over real UDP sockets.
func TestEndToEnd(t *testing.T) {
	fake, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer fake.Close()

	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.ServerAddress = fake.LocalAddr().String()
	cfg.DataDir = t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := referee.New(cfg, store.Store{Dir: cfg.DataDir}, log, nil)
	r, err := New(cfg, eng, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	nps := r.conn.LocalAddr().(*net.UDPAddr)

	// Collect everything NPS sends to the fake server.
	got := make(chan []byte, 512)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, _, err := fake.ReadFromUDP(buf)
			if err != nil {
				return
			}
			got <- append([]byte(nil), buf[:n]...)
		}
	}()
	send := func(ev any) {
		if _, err := fake.WriteToUDP(acudp.EncodeEvent(ev), nps); err != nil {
			t.Fatal(err)
		}
	}

	// Startup: interval, session info request, 64 car info requests.
	wantFirst := map[byte]bool{acudp.CmdRealtimePosInterval: false, acudp.CmdGetSessionInfo: false, acudp.CmdGetCarInfo: false}
	deadline := time.After(2 * time.Second)
	for n := 0; n < 66; n++ {
		select {
		case b := <-got:
			wantFirst[b[0]] = true
		case <-deadline:
			t.Fatalf("startup commands missing: %v", wantFirst)
		}
	}
	for k, v := range wantFirst {
		if !v {
			t.Fatalf("startup command %d not sent", k)
		}
	}

	// Garbage and empty packets must not hurt.
	fake.WriteToUDP([]byte{}, nps)
	fake.WriteToUDP([]byte{acudp.MsgLapCompleted, 1}, nps)
	fake.WriteToUDP([]byte{250, 1, 2, 3}, nps)

	send(acudp.SessionInfo{New: true, Track: "ks_monza", Name: "Race", Type: acudp.SessionRace, Laps: 20})
	send(acudp.Connection{DriverName: "Mario Rossi", DriverGUID: "g1", CarID: 3, CarModel: "gt3"})
	for i := 1; i <= 3; i++ {
		send(acudp.LapCompleted{CarID: 3, Cuts: 1, Leaderboard: []acudp.LeaderboardEntry{{CarID: 3, Laps: uint16(i)}}})
	}

	var broadcast string
	timeout := time.After(2 * time.Second)
	for broadcast == "" {
		select {
		case b := <-got:
			if b[0] == acudp.CmdBroadcastChat {
				if m := decodeWide(b[1:]); strings.HasPrefix(m, "#nps rc|") {
					broadcast = m
				}
			}
		case <-timeout:
			t.Fatal("no penalty broadcast received")
		}
	}
	if !strings.Contains(broadcast, "Mario Rossi") || !strings.Contains(broadcast, "5s time penalty") {
		t.Fatalf("unexpected broadcast %q", broadcast)
	}
}

func decodeWide(b []byte) string {
	n := int(b[0])
	r := make([]rune, n)
	for i := 0; i < n; i++ {
		o := 1 + i*4
		r[i] = rune(uint32(b[o]) | uint32(b[o+1])<<8 | uint32(b[o+2])<<16 | uint32(b[o+3])<<24)
	}
	return string(r)
}

type panicky struct{ calls int }

func (p *panicky) StartupActions() []any { return nil }
func (p *panicky) Handle(ev any, now time.Time) []any {
	p.calls++
	if p.calls == 1 {
		panic("simulated bug")
	}
	return []any{referee.Broadcast{Text: "still alive"}}
}

// TestPanicDoesNotStopNPS: a bug while handling one packet is logged and
// NPS carries on with the next one.
func TestPanicDoesNotStopNPS(t *testing.T) {
	fake, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer fake.Close()
	cfg := config.Default()
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.ServerAddress = fake.LocalAddr().String()
	r, err := New(cfg, &panicky{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	nps := r.conn.LocalAddr().(*net.UDPAddr)

	fake.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	fake.ReadFromUDP(buf) // realtime interval command

	pkt := acudp.EncodeEvent(acudp.Version{Protocol: 4})
	fake.WriteToUDP(pkt, nps) // panics inside the handler
	fake.WriteToUDP(pkt, nps) // must still be handled
	for {
		n, _, err := fake.ReadFromUDP(buf)
		if err != nil {
			t.Fatal("NPS stopped responding after a panic")
		}
		if buf[0] == acudp.CmdBroadcastChat && strings.Contains(decodeWide(buf[1:n]), "still alive") {
			return
		}
	}
}
