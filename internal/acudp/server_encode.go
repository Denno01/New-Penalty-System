package acudp

import "math"

// The functions in this file encode packets the way acServer does. NPS never
// needs them in production; they exist for tests and for the simulator in
// cmd/nps-sim, so the referee can be exercised without a real server.

func (w *writer) f32(v float32) { w.u32(math.Float32bits(v)) }
func (w *writer) vec3(v Vec3)   { w.f32(v.X); w.f32(v.Y); w.f32(v.Z) }

func (w *writer) str(s string) {
	if len(s) > 255 {
		s = s[:255]
	}
	w.u8(byte(len(s)))
	w.b = append(w.b, s...)
}

// EncodeEvent encodes any event struct from this package as acServer would.
func EncodeEvent(ev any) []byte {
	w := &writer{}
	switch e := ev.(type) {
	case SessionInfo:
		if e.New {
			w.u8(MsgNewSession)
		} else {
			w.u8(MsgSessionInfo)
		}
		w.u8(e.ProtocolVersion)
		w.u8(e.SessionIndex)
		w.u8(e.CurrentIndex)
		w.u8(e.SessionCount)
		w.wstr(e.ServerName)
		w.str(e.Track)
		w.str(e.TrackConfig)
		w.str(e.Name)
		w.u8(e.Type)
		w.u16(e.TimeMinutes)
		w.u16(e.Laps)
		w.u16(e.WaitTime)
		w.u8(e.AmbientTemp)
		w.u8(e.RoadTemp)
		w.str(e.WeatherGraphics)
		w.u32(uint32(e.ElapsedMS))
	case Connection:
		if e.Closed {
			w.u8(MsgConnectionClosed)
		} else {
			w.u8(MsgNewConnection)
		}
		w.wstr(e.DriverName)
		w.wstr(e.DriverGUID)
		w.u8(e.CarID)
		w.str(e.CarModel)
		w.str(e.CarSkin)
	case CarUpdate:
		w.u8(MsgCarUpdate)
		w.u8(e.CarID)
		w.vec3(e.Pos)
		w.vec3(e.Velocity)
		w.u8(e.Gear)
		w.u16(e.EngineRPM)
		w.f32(e.Spline)
	case CarInfo:
		w.u8(MsgCarInfo)
		w.u8(e.CarID)
		if e.IsConnected {
			w.u8(1)
		} else {
			w.u8(0)
		}
		w.wstr(e.CarModel)
		w.wstr(e.CarSkin)
		w.wstr(e.DriverName)
		w.wstr(e.DriverTeam)
		w.wstr(e.DriverGUID)
	case EndSession:
		w.u8(MsgEndSession)
		w.wstr(e.ResultsFile)
	case Version:
		w.u8(MsgVersion)
		w.u8(e.Protocol)
	case Chat:
		w.u8(MsgChat)
		w.u8(e.CarID)
		w.wstr(e.Message)
	case ClientLoaded:
		w.u8(MsgClientLoaded)
		w.u8(e.CarID)
	case ServerError:
		w.u8(MsgError)
		w.wstr(e.Message)
	case LapCompleted:
		w.u8(MsgLapCompleted)
		w.u8(e.CarID)
		w.u32(e.LapTimeMS)
		w.u8(e.Cuts)
		w.u8(byte(len(e.Leaderboard)))
		for _, l := range e.Leaderboard {
			w.u8(l.CarID)
			w.u32(l.LapTimeMS)
			w.u16(l.Laps)
			if l.Completed {
				w.u8(1)
			} else {
				w.u8(0)
			}
		}
		w.f32(e.GripLevel)
	case ClientEvent:
		w.u8(MsgClientEvent)
		w.u8(e.Type)
		w.u8(e.CarID)
		if e.Type == ClientEventCollisionWithCar {
			w.u8(e.OtherCarID)
		}
		w.f32(e.ImpactSpeed)
		w.vec3(e.WorldPos)
		w.vec3(e.RelPos)
	default:
		return nil
	}
	return w.b
}
