// Package acudp implements the Assetto Corsa dedicated server UDP plugin
// protocol: decoding the events acServer sends to a plugin and encoding the
// commands a plugin sends back.
//
// Strings come in two flavours on the wire:
//   - "string":  1 length byte followed by that many single-byte characters
//   - "wstring": 1 length byte followed by that many UTF-32LE code points
package acudp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// Event (server -> plugin) message types.
const (
	MsgNewSession       byte = 50
	MsgNewConnection    byte = 51
	MsgConnectionClosed byte = 52
	MsgCarUpdate        byte = 53
	MsgCarInfo          byte = 54
	MsgEndSession       byte = 55
	MsgVersion          byte = 56
	MsgChat             byte = 57
	MsgClientLoaded     byte = 58
	MsgSessionInfo      byte = 59
	MsgError            byte = 60
	MsgLapCompleted     byte = 73
	MsgClientEvent      byte = 130
)

// Command (plugin -> server) message types.
const (
	CmdRealtimePosInterval byte = 200
	CmdGetCarInfo          byte = 201
	CmdSendChat            byte = 202
	CmdBroadcastChat       byte = 203
	CmdGetSessionInfo      byte = 204
	CmdSetSessionInfo      byte = 205
	CmdKickUser            byte = 206
	CmdNextSession         byte = 207
	CmdRestartSession      byte = 208
	CmdAdminCommand        byte = 209
)

// Client event sub-types.
const (
	ClientEventCollisionWithCar byte = 10
	ClientEventCollisionWithEnv byte = 11
)

// Session types as reported by acServer.
const (
	SessionBooking  byte = 0
	SessionPractice byte = 1
	SessionQualify  byte = 2
	SessionRace     byte = 3
)

// ErrShortPacket is returned when a packet ends before all fields are read.
var ErrShortPacket = errors.New("acudp: packet too short")

// Vec3 is a world-space vector (metres or metres/second).
type Vec3 struct{ X, Y, Z float32 }

// Length returns the magnitude of the vector.
func (v Vec3) Length() float64 {
	return math.Sqrt(float64(v.X)*float64(v.X) + float64(v.Y)*float64(v.Y) + float64(v.Z)*float64(v.Z))
}

// SessionInfo is sent for MsgNewSession and MsgSessionInfo.
type SessionInfo struct {
	New             bool // true for MsgNewSession
	ProtocolVersion byte
	SessionIndex    byte
	CurrentIndex    byte
	SessionCount    byte
	ServerName      string
	Track           string
	TrackConfig     string
	Name            string
	Type            byte
	TimeMinutes     uint16
	Laps            uint16
	WaitTime        uint16
	AmbientTemp     byte
	RoadTemp        byte
	WeatherGraphics string
	ElapsedMS       int32
}

// Connection is sent for MsgNewConnection and MsgConnectionClosed.
type Connection struct {
	Closed     bool
	DriverName string
	DriverGUID string
	CarID      byte
	CarModel   string
	CarSkin    string
}

// CarUpdate is the realtime position report for one car.
type CarUpdate struct {
	CarID     byte
	Pos       Vec3
	Velocity  Vec3
	Gear      byte
	EngineRPM uint16
	Spline    float32 // normalised position along the track, 0..1
}

// SpeedKmh returns the car's speed in km/h.
func (c CarUpdate) SpeedKmh() float64 { return c.Velocity.Length() * 3.6 }

// CarInfo answers CmdGetCarInfo.
type CarInfo struct {
	CarID       byte
	IsConnected bool
	CarModel    string
	CarSkin     string
	DriverName  string
	DriverTeam  string
	DriverGUID  string
}

// EndSession carries the path of the JSON results file acServer wrote.
type EndSession struct{ ResultsFile string }

// Version reports the protocol version.
type Version struct{ Protocol byte }

// Chat is a chat line typed by a driver.
type Chat struct {
	CarID   byte
	Message string
}

// ClientLoaded is sent when a driver has finished loading into the session.
type ClientLoaded struct{ CarID byte }

// ServerError is an error string from acServer.
type ServerError struct{ Message string }

// LeaderboardEntry is one row of the leaderboard sent with a completed lap.
type LeaderboardEntry struct {
	CarID     byte
	LapTimeMS uint32
	Laps      uint16
	Completed bool
}

// LapCompleted is sent whenever any car crosses the line.
type LapCompleted struct {
	CarID       byte
	LapTimeMS   uint32
	Cuts        byte // acServer's own cut count for the lap
	Leaderboard []LeaderboardEntry
	GripLevel   float32
}

// ClientEvent is a collision report.
type ClientEvent struct {
	Type        byte
	CarID       byte
	OtherCarID  byte // only for ClientEventCollisionWithCar
	ImpactSpeed float32
	WorldPos    Vec3
	RelPos      Vec3
}

// reader is a bounds-checked little-endian cursor.
type reader struct {
	b   []byte
	off int
	err error
}

func (r *reader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if r.off+n > len(r.b) {
		r.err = ErrShortPacket
		return false
	}
	return true
}

func (r *reader) u8() byte {
	if !r.need(1) {
		return 0
	}
	v := r.b[r.off]
	r.off++
	return v
}

func (r *reader) u16() uint16 {
	if !r.need(2) {
		return 0
	}
	v := binary.LittleEndian.Uint16(r.b[r.off:])
	r.off += 2
	return v
}

func (r *reader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b[r.off:])
	r.off += 4
	return v
}

func (r *reader) f32() float32 { return math.Float32frombits(r.u32()) }

func (r *reader) vec3() Vec3 { return Vec3{r.f32(), r.f32(), r.f32()} }

func (r *reader) str() string {
	n := int(r.u8())
	if !r.need(n) {
		return ""
	}
	s := string(r.b[r.off : r.off+n])
	r.off += n
	return s
}

func (r *reader) wstr() string {
	n := int(r.u8())
	if !r.need(n * 4) {
		return ""
	}
	runes := make([]rune, n)
	for i := 0; i < n; i++ {
		runes[i] = rune(binary.LittleEndian.Uint32(r.b[r.off:]))
		r.off += 4
	}
	return string(runes)
}

// Decode parses one packet from acServer. It returns one of the event
// structs above (by value). Unknown message types return an error so the
// caller can log and ignore them.
func Decode(b []byte) (any, error) {
	if len(b) == 0 {
		return nil, ErrShortPacket
	}
	r := &reader{b: b, off: 1}
	var ev any
	switch b[0] {
	case MsgNewSession, MsgSessionInfo:
		ev = SessionInfo{
			New:             b[0] == MsgNewSession,
			ProtocolVersion: r.u8(),
			SessionIndex:    r.u8(),
			CurrentIndex:    r.u8(),
			SessionCount:    r.u8(),
			ServerName:      r.wstr(),
			Track:           r.str(),
			TrackConfig:     r.str(),
			Name:            r.str(),
			Type:            r.u8(),
			TimeMinutes:     r.u16(),
			Laps:            r.u16(),
			WaitTime:        r.u16(),
			AmbientTemp:     r.u8(),
			RoadTemp:        r.u8(),
			WeatherGraphics: r.str(),
			ElapsedMS:       int32(r.u32()),
		}
	case MsgNewConnection, MsgConnectionClosed:
		ev = Connection{
			Closed:     b[0] == MsgConnectionClosed,
			DriverName: r.wstr(),
			DriverGUID: r.wstr(),
			CarID:      r.u8(),
			CarModel:   r.str(),
			CarSkin:    r.str(),
		}
	case MsgCarUpdate:
		ev = CarUpdate{
			CarID:     r.u8(),
			Pos:       r.vec3(),
			Velocity:  r.vec3(),
			Gear:      r.u8(),
			EngineRPM: r.u16(),
			Spline:    r.f32(),
		}
	case MsgCarInfo:
		ev = CarInfo{
			CarID:       r.u8(),
			IsConnected: r.u8() != 0,
			CarModel:    r.wstr(),
			CarSkin:     r.wstr(),
			DriverName:  r.wstr(),
			DriverTeam:  r.wstr(),
			DriverGUID:  r.wstr(),
		}
	case MsgEndSession:
		ev = EndSession{ResultsFile: r.wstr()}
	case MsgVersion:
		ev = Version{Protocol: r.u8()}
	case MsgChat:
		ev = Chat{CarID: r.u8(), Message: r.wstr()}
	case MsgClientLoaded:
		ev = ClientLoaded{CarID: r.u8()}
	case MsgError:
		ev = ServerError{Message: r.wstr()}
	case MsgLapCompleted:
		lc := LapCompleted{CarID: r.u8(), LapTimeMS: r.u32(), Cuts: r.u8()}
		n := int(r.u8())
		for i := 0; i < n && r.err == nil; i++ {
			lc.Leaderboard = append(lc.Leaderboard, LeaderboardEntry{
				CarID:     r.u8(),
				LapTimeMS: r.u32(),
				Laps:      r.u16(),
				Completed: r.u8() != 0,
			})
		}
		lc.GripLevel = r.f32()
		ev = lc
	case MsgClientEvent:
		ce := ClientEvent{Type: r.u8(), CarID: r.u8()}
		if ce.Type == ClientEventCollisionWithCar {
			ce.OtherCarID = r.u8()
		}
		ce.ImpactSpeed = r.f32()
		ce.WorldPos = r.vec3()
		ce.RelPos = r.vec3()
		ev = ce
	default:
		return nil, fmt.Errorf("acudp: unknown message type %d", b[0])
	}
	if r.err != nil {
		return nil, fmt.Errorf("acudp: decoding type %d: %w", b[0], r.err)
	}
	return ev, nil
}

// writer builds command packets.
type writer struct{ b []byte }

func (w *writer) u8(v byte)    { w.b = append(w.b, v) }
func (w *writer) u16(v uint16) { w.b = binary.LittleEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32) { w.b = binary.LittleEndian.AppendUint32(w.b, v) }

// wstr writes a UTF-32LE string, truncated to the 255 code point limit.
func (w *writer) wstr(s string) {
	runes := []rune(s)
	if len(runes) > 255 {
		runes = runes[:255]
	}
	w.u8(byte(len(runes)))
	for _, c := range runes {
		w.u32(uint32(c))
	}
}

// EncodeRealtimePosInterval asks acServer to send CarUpdate packets every
// intervalMS milliseconds.
func EncodeRealtimePosInterval(intervalMS uint16) []byte {
	w := &writer{}
	w.u8(CmdRealtimePosInterval)
	w.u16(intervalMS)
	return w.b
}

// EncodeGetCarInfo requests a CarInfo packet for carID.
func EncodeGetCarInfo(carID byte) []byte { return []byte{CmdGetCarInfo, carID} }

// EncodeSendChat sends a private chat message to one car.
func EncodeSendChat(carID byte, msg string) []byte {
	w := &writer{}
	w.u8(CmdSendChat)
	w.u8(carID)
	w.wstr(msg)
	return w.b
}

// EncodeBroadcastChat sends a chat message to every car.
func EncodeBroadcastChat(msg string) []byte {
	w := &writer{}
	w.u8(CmdBroadcastChat)
	w.wstr(msg)
	return w.b
}

// EncodeGetSessionInfo requests SessionInfo; index -1 means the current one.
func EncodeGetSessionInfo(index int16) []byte {
	w := &writer{}
	w.u8(CmdGetSessionInfo)
	w.u16(uint16(index))
	return w.b
}

// EncodeKickUser kicks the driver in carID.
func EncodeKickUser(carID byte) []byte { return []byte{CmdKickUser, carID} }

// EncodeAdminCommand runs a server admin command such as "/ballast 3 20".
func EncodeAdminCommand(cmd string) []byte {
	w := &writer{}
	w.u8(CmdAdminCommand)
	w.wstr(cmd)
	return w.b
}
