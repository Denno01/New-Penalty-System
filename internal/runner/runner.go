// Package runner connects the referee engine to acServer over UDP.
//
// Design rules, learned the hard way:
//   - NPS runs as its own process. If it dies, acServer keeps running.
//   - A bug while handling one packet must never stop NPS: every event is
//     handled inside recover(), logged, and skipped.
//   - Other plugins can be chained behind NPS (forward_address), so NPS can
//     sit in front of sTracker, KMR etc.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"
	"time"

	"github.com/Denno01/New-Penalty-System/internal/acudp"
	"github.com/Denno01/New-Penalty-System/internal/config"
	"github.com/Denno01/New-Penalty-System/internal/referee"
)

// Handler is what the runner feeds events to (the referee engine).
type Handler interface {
	Handle(ev any, now time.Time) []any
	StartupActions() []any
}

// Runner owns the sockets and the event loop.
type Runner struct {
	cfg    config.Config
	engine Handler
	log    *slog.Logger

	conn    *net.UDPConn // receives events from acServer, sends commands to it
	server  *net.UDPAddr
	fwdConn *net.UDPConn // talks to a chained plugin
	fwdAddr *net.UDPAddr
	now     func() time.Time
}

// New opens the sockets.
func New(cfg config.Config, engine Handler, log *slog.Logger) (*Runner, error) {
	listen, err := net.ResolveUDPAddr("udp", cfg.Server.Listen)
	if err != nil {
		return nil, fmt.Errorf("server.listen: %w", err)
	}
	server, err := net.ResolveUDPAddr("udp", cfg.Server.ServerAddress)
	if err != nil {
		return nil, fmt.Errorf("server.server_address: %w", err)
	}
	conn, err := net.ListenUDP("udp", listen)
	if err != nil {
		return nil, fmt.Errorf("listening on %s: %w", cfg.Server.Listen, err)
	}
	r := &Runner{cfg: cfg, engine: engine, log: log, conn: conn, server: server, now: time.Now}
	if cfg.Server.ForwardAddress != "" {
		r.fwdAddr, err = net.ResolveUDPAddr("udp", cfg.Server.ForwardAddress)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("server.forward_address: %w", err)
		}
		fl, err := net.ResolveUDPAddr("udp", cfg.Server.ForwardListen)
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("server.forward_listen: %w", err)
		}
		if r.fwdConn, err = net.ListenUDP("udp", fl); err != nil {
			conn.Close()
			return nil, fmt.Errorf("listening on %s: %w", cfg.Server.ForwardListen, err)
		}
	}
	return r, nil
}

// Close releases the sockets.
func (r *Runner) Close() {
	r.conn.Close()
	if r.fwdConn != nil {
		r.fwdConn.Close()
	}
}

// Run processes events until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	go func() { <-ctx.Done(); r.Close() }()

	if r.fwdConn != nil {
		go r.relayFromChained()
	}
	r.send(acudp.EncodeRealtimePosInterval(uint16(r.cfg.Server.RealtimeIntervalMS)))
	r.dispatch(r.engine.StartupActions())
	r.log.Info("NPS running", "listen", r.cfg.Server.Listen, "server", r.cfg.Server.ServerAddress)

	buf := make([]byte, 65535)
	for {
		n, from, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			r.log.Warn("udp read failed", "err", err)
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		if r.fwdConn != nil {
			r.fwdConn.WriteToUDP(pkt, r.fwdAddr)
		}
		r.handlePacket(pkt, from)
	}
}

// handlePacket decodes and handles one packet. It can never panic.
func (r *Runner) handlePacket(pkt []byte, from *net.UDPAddr) {
	if len(pkt) == 0 {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Error("BUG: recovered from panic while handling a packet; NPS keeps running",
				"panic", rec, "type", pkt[0], "stack", string(debug.Stack()))
		}
	}()
	ev, err := acudp.Decode(pkt)
	if err != nil {
		r.log.Debug("ignoring packet", "err", err, "from", from)
		return
	}
	if v, ok := ev.(acudp.Version); ok {
		r.log.Info("acServer plugin protocol", "version", v.Protocol)
	}
	r.dispatch(r.engine.Handle(ev, r.now()))
}

// relayFromChained passes commands from a chained plugin to acServer.
func (r *Runner) relayFromChained() {
	buf := make([]byte, 65535)
	for {
		n, _, err := r.fwdConn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		r.send(append([]byte(nil), buf[:n]...))
	}
}

func (r *Runner) send(b []byte) {
	if _, err := r.conn.WriteToUDP(b, r.server); err != nil {
		r.log.Warn("sending to acServer failed", "err", err)
	}
}

func (r *Runner) dispatch(actions []any) {
	for _, a := range actions {
		switch v := a.(type) {
		case referee.ChatTo:
			r.send(acudp.EncodeSendChat(v.CarID, v.Text))
		case referee.Broadcast:
			r.send(acudp.EncodeBroadcastChat(v.Text))
		case referee.Kick:
			r.send(acudp.EncodeKickUser(v.CarID))
		case referee.RequestCarInfo:
			r.send(acudp.EncodeGetCarInfo(v.CarID))
		case referee.RequestSessionInfo:
			r.send(acudp.EncodeGetSessionInfo(-1))
		default:
			r.log.Warn("unknown action", "action", fmt.Sprintf("%T", a))
		}
	}
}
