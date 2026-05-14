package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net"
	"os"
	"sync"
	"time"

	"fourport/internal/protocol"
)

type Config struct {
	AgentID          string             `json:"agent_id"`
	AgentSecret      string             `json:"agent_secret"`
	RelayAddr        string             `json:"relay_addr"`
	HeartbeatSeconds int                `json:"heartbeat_seconds"`
	Services         []protocol.Service `json:"services"`
}

type runtime struct {
	cfg Config

	conn net.Conn
	send chan protocol.Frame
	done chan struct{}

	mu      sync.Mutex
	streams map[uint32]net.Conn
}

func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	normalizeConfig(&cfg)
	if cfg.AgentID == "" || cfg.AgentSecret == "" || cfg.RelayAddr == "" {
		return Config{}, errors.New("agent_id, agent_secret and relay_addr are required")
	}
	return cfg, nil
}

func Run(ctx context.Context, cfg Config) error {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := runOnce(ctx, cfg); err != nil {
			attempt++
			wait := backoff(attempt)
			log.Printf("agent disconnected, retrying in %s: %v", wait, err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
			continue
		}
		attempt = 0
	}
}

func runOnce(ctx context.Context, cfg Config) error {
	conn, err := net.Dial("tcp", cfg.RelayAddr)
	if err != nil {
		return err
	}

	rt := &runtime{
		cfg:     cfg,
		conn:    conn,
		send:    make(chan protocol.Frame, 256),
		done:    make(chan struct{}),
		streams: make(map[uint32]net.Conn),
	}
	defer func() {
		close(rt.done)
		_ = conn.Close()
		rt.closeAllStreams()
	}()

	if err := protocol.WriteJSON(conn, protocol.MsgHello, 0, protocol.Hello{Version: protocol.Version, Role: protocol.RoleAgent}); err != nil {
		return err
	}
	if err := protocol.WriteJSON(conn, protocol.MsgAuth, 0, protocol.Auth{AgentID: cfg.AgentID, Secret: cfg.AgentSecret}); err != nil {
		return err
	}
	if err := protocol.WriteJSON(conn, protocol.MsgRegisterAgent, 0, protocol.RegisterAgent{AgentID: cfg.AgentID}); err != nil {
		return err
	}
	for _, service := range cfg.Services {
		if !service.Enabled {
			continue
		}
		if err := protocol.WriteJSON(conn, protocol.MsgDeclareService, 0, protocol.DeclareService{Service: service}); err != nil {
			return err
		}
	}

	log.Printf("agent connected relay=%s services=%d", cfg.RelayAddr, len(cfg.Services))

	errCh := make(chan error, 2)
	go rt.writeLoop(errCh)
	go rt.heartbeatLoop(ctx)

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		default:
		}

		frame, err := protocol.ReadFrame(conn)
		if err != nil {
			return err
		}

		switch frame.Type {
		case protocol.MsgOpenStream:
			if err := rt.handleOpenStream(frame); err != nil {
				_ = rt.sendFrame(protocol.Frame{
					Type:     protocol.MsgError,
					StreamID: frame.StreamID,
					Payload:  mustJSON(protocol.ErrorMessage{Code: protocol.ErrLocalDialFailed, Message: err.Error()}),
				})
			}
		case protocol.MsgStreamData:
			if err := rt.handleStreamData(frame); err != nil {
				rt.closeStream(frame.StreamID)
			}
		case protocol.MsgStreamClose:
			rt.closeStream(frame.StreamID)
		case protocol.MsgPing:
			_ = rt.sendFrame(protocol.Frame{Type: protocol.MsgPong})
		case protocol.MsgPong:
		case protocol.MsgError:
			var msg protocol.ErrorMessage
			_ = protocol.DecodeJSON(frame, &msg)
			log.Printf("relay error code=%s message=%s", msg.Code, msg.Message)
		default:
			log.Printf("ignore relay message type=%d", frame.Type)
		}
	}
}

func (rt *runtime) handleOpenStream(frame protocol.Frame) error {
	var req protocol.OpenStream
	if err := protocol.DecodeJSON(frame, &req); err != nil {
		return err
	}

	service, ok := rt.lookupService(req.ServiceID)
	if !ok {
		return fmt.Errorf("unknown service %s", req.ServiceID)
	}

	target := fmt.Sprintf("%s:%d", service.LocalHost, service.LocalPort)
	conn, err := net.Dial("tcp", target)
	if err != nil {
		return fmt.Errorf("dial local service %s: %w", target, err)
	}

	rt.mu.Lock()
	rt.streams[frame.StreamID] = conn
	rt.mu.Unlock()

	go rt.pipeLocalToRelay(frame.StreamID, conn)
	return nil
}

func (rt *runtime) handleStreamData(frame protocol.Frame) error {
	rt.mu.Lock()
	conn := rt.streams[frame.StreamID]
	rt.mu.Unlock()
	if conn == nil {
		return net.ErrClosed
	}
	_, err := conn.Write(frame.Payload)
	return err
}

func (rt *runtime) pipeLocalToRelay(streamID uint32, conn net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			payload := make([]byte, n)
			copy(payload, buf[:n])
			if sendErr := rt.sendFrame(protocol.Frame{Type: protocol.MsgStreamData, StreamID: streamID, Payload: payload}); sendErr != nil {
				rt.closeStream(streamID)
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("stream=%d local read error: %v", streamID, err)
			}
			_ = rt.sendFrame(protocol.Frame{Type: protocol.MsgStreamClose, StreamID: streamID})
			rt.closeStream(streamID)
			return
		}
	}
}

func (rt *runtime) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(rt.cfg.HeartbeatSeconds) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-rt.done:
			return
		case <-ticker.C:
			_ = rt.sendFrame(protocol.Frame{Type: protocol.MsgPing})
		}
	}
}

func (rt *runtime) writeLoop(errCh chan<- error) {
	for {
		select {
		case <-rt.done:
			return
		case frame := <-rt.send:
			if err := protocol.WriteFrame(rt.conn, frame); err != nil {
				errCh <- err
				return
			}
		}
	}
}

func (rt *runtime) sendFrame(frame protocol.Frame) error {
	select {
	case <-rt.done:
		return net.ErrClosed
	case rt.send <- frame:
		return nil
	}
}

func (rt *runtime) closeStream(streamID uint32) {
	rt.mu.Lock()
	conn := rt.streams[streamID]
	delete(rt.streams, streamID)
	rt.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (rt *runtime) closeAllStreams() {
	rt.mu.Lock()
	streams := rt.streams
	rt.streams = make(map[uint32]net.Conn)
	rt.mu.Unlock()

	for _, conn := range streams {
		_ = conn.Close()
	}
}

func (rt *runtime) lookupService(serviceID string) (protocol.Service, bool) {
	for _, service := range rt.cfg.Services {
		if service.Enabled && service.ServiceID == serviceID {
			return service, true
		}
	}
	return protocol.Service{}, false
}

func backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	wait := time.Duration(1<<min(attempt-1, 5)) * time.Second
	jitter := time.Duration(rand.Intn(300)) * time.Millisecond
	return wait + jitter
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func mustJSON(v any) []byte {
	payload, _ := protocol.EncodeJSON(v)
	return payload
}
