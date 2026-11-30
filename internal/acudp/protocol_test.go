package acudp

import (
	"errors"
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	events := []any{
		SessionInfo{New: true, ProtocolVersion: 4, SessionCount: 3, ServerName: "NPS Lega Italia ⚑",
			Track: "ks_monza", TrackConfig: "", Name: "Race", Type: SessionRace, Laps: 20,
			AmbientTemp: 22, RoadTemp: 30, WeatherGraphics: "sol_01_clear", ElapsedMS: -5000},
		Connection{DriverName: "Mario Rossi", DriverGUID: "76561198000000000", CarID: 7, CarModel: "ks_ferrari_488_gt3", CarSkin: "red"},
		Connection{Closed: true, DriverName: "Luca", DriverGUID: "1", CarID: 2},
		CarUpdate{CarID: 3, Pos: Vec3{1, 2, 3}, Velocity: Vec3{10, 0, 0}, Gear: 4, EngineRPM: 7200, Spline: 0.5},
		CarInfo{CarID: 1, IsConnected: true, CarModel: "m", CarSkin: "s", DriverName: "d", DriverTeam: "t", DriverGUID: "g"},
		EndSession{ResultsFile: "results/2026_11_30_RACE.json"},
		Version{Protocol: 4},
		Chat{CarID: 5, Message: "ciao àèì"},
		ClientLoaded{CarID: 9},
		ServerError{Message: "boom"},
		LapCompleted{CarID: 1, LapTimeMS: 105123, Cuts: 2, Leaderboard: []LeaderboardEntry{
			{CarID: 1, LapTimeMS: 105123, Laps: 3, Completed: false}, {CarID: 2, LapTimeMS: 0, Laps: 2}}, GripLevel: 0.98},
		ClientEvent{Type: ClientEventCollisionWithCar, CarID: 1, OtherCarID: 2, ImpactSpeed: 40, WorldPos: Vec3{1, 1, 1}, RelPos: Vec3{0, 0, 1}},
		ClientEvent{Type: ClientEventCollisionWithEnv, CarID: 1, ImpactSpeed: 80},
	}
	for _, ev := range events {
		b := EncodeEvent(ev)
		got, err := Decode(b)
		if err != nil {
			t.Fatalf("%T: %v", ev, err)
		}
		if !reflect.DeepEqual(got, ev) {
			t.Errorf("%T round trip:\n got %+v\nwant %+v", ev, got, ev)
		}
	}
}

func TestTruncatedPacketsNeverPanic(t *testing.T) {
	b := EncodeEvent(LapCompleted{CarID: 1, Leaderboard: []LeaderboardEntry{{CarID: 1}, {CarID: 2}}})
	for i := 0; i < len(b); i++ {
		if _, err := Decode(b[:i]); err == nil {
			t.Fatalf("expected error for %d/%d bytes", i, len(b))
		}
	}
	if _, err := Decode(nil); !errors.Is(err, ErrShortPacket) {
		t.Fatalf("nil packet: %v", err)
	}
	if _, err := Decode([]byte{99}); err == nil {
		t.Fatal("unknown type should error")
	}
}

func TestCommands(t *testing.T) {
	if got := EncodeRealtimePosInterval(200); !reflect.DeepEqual(got, []byte{200, 200, 0}) {
		t.Errorf("interval: %v", got)
	}
	if got := EncodeBroadcastChat("ok"); !reflect.DeepEqual(got, []byte{203, 2, 'o', 0, 0, 0, 'k', 0, 0, 0}) {
		t.Errorf("broadcast: %v", got)
	}
	if got := EncodeSendChat(4, "a"); !reflect.DeepEqual(got, []byte{202, 4, 1, 'a', 0, 0, 0}) {
		t.Errorf("send chat: %v", got)
	}
	if got := EncodeGetSessionInfo(-1); !reflect.DeepEqual(got, []byte{204, 0xff, 0xff}) {
		t.Errorf("session info: %v", got)
	}
	long := make([]rune, 300)
	for i := range long {
		long[i] = 'x'
	}
	if got := EncodeAdminCommand(string(long)); got[1] != 255 || len(got) != 2+255*4 {
		t.Errorf("long string not truncated: len=%d n=%d", len(got), got[1])
	}
}

func TestSpeed(t *testing.T) {
	c := CarUpdate{Velocity: Vec3{X: 3, Z: 4}}
	if s := c.SpeedKmh(); s < 17.99 || s > 18.01 {
		t.Errorf("speed = %v, want 18", s)
	}
}
