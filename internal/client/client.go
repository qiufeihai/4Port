package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"fourport/internal/protocol"
)

type Config struct {
	RelayAddr        string
	Token            string
	LocalHost        string
	LocalPort        int
	HeartbeatSeconds int
}

type runtime struct {
	cfg Config

	conn net.Conn
	send chan protocol.Frame
	done chan struct{}

	streamSeq atomic.Uint32

	mu      sync.Mutex
	streams map[uint32]net.Conn
}

func Run(ctx context.Context, cfg Config) error {
	if cfg.HeartbeatSeconds <= 0 {
		cfg.HeartbeatSeconds = 15
	}

	conn, err := net.Dial("tcp", cfg.RelayAddr)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	rt := &runtime{
		cfg:     cfg,
		conn:    conn,
		send:    make(chan protocol.Frame, 256),
		done:    make(chan struct{}),
		streams: make(map[uint32]net.Conn),
	}
	defer func() {
		close(rt.done)
		rt.closeAllStreams()
	}()

	if err := protocol.WriteJSON(conn, protocol.MsgHello, 0, protocol.Hello{Version: protocol.Version, Role: protocol.RoleClient}); err != nil {
		return err
	}
	if err := protocol.WriteJSON(conn, protocol.MsgAuth, 0, protocol.Auth{Token: cfg.Token}); err != nil {
		return err
	}

	bindAddr := fmt.Sprintf("%s:%d", cfg.LocalHost, cfg.LocalPort)
	ln, err := net.Listen("tcp", bindAddr)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	log.Printf("client ready: connect your app to %s", bindAddr)

	errCh := make(chan error, 3)
	go rt.writeLoop(errCh)
	go rt.readLoop(errCh)
	go rt.heartbeatLoop(ctx)
	go rt.acceptLoop(ln, errCh)

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}

func (rt *runtime) acceptLoop(ln net.Listener, errCh chan<- error) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-rt.done:
				return
			default:
				errCh <- err
				return
			}
		}

		streamID := rt.streamSeq.Add(1)
		rt.mu.Lock()
		rt.streams[streamID] = conn
		rt.mu.Unlock()

		if err := rt.sendFrame(protocol.Frame{Type: protocol.MsgOpenStream, StreamID: streamID, Payload: mustJSON(protocol.OpenStream{})}); err != nil {
			_ = conn.Close()
			rt.closeStream(streamID)
			errCh <- err
			return
		}

		go rt.pipeLocalToRelay(streamID, conn)
	}
}

func (rt *runtime) readLoop(errCh chan<- error) {
	for {
		frame, err := protocol.ReadFrame(rt.conn)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				errCh <- err
			} else {
				errCh <- fmt.Errorf("relay connection closed")
			}
			return
		}

		switch frame.Type {
		case protocol.MsgStreamData:
			if err := rt.handleStreamData(frame); err != nil {
				rt.closeStream(frame.StreamID)
			}
		case protocol.MsgStreamClose:
			rt.closeStream(frame.StreamID)
		case protocol.MsgError:
			var msg protocol.ErrorMessage
			_ = protocol.DecodeJSON(frame, &msg)
			log.Printf("relay error stream=%d code=%s message=%s", frame.StreamID, msg.Code, msg.Message)
			rt.closeStream(frame.StreamID)
		case protocol.MsgPing:
			_ = rt.sendFrame(protocol.Frame{Type: protocol.MsgPong})
		case protocol.MsgPong:
		default:
			log.Printf("ignore relay message type=%d", frame.Type)
		}
	}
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

func mustJSON(v any) []byte {
	payload, _ := protocol.EncodeJSON(v)
	return payload
}
