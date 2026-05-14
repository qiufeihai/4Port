package relay

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"fourport/internal/auth"
	"fourport/internal/protocol"
)

type ServerConfig struct {
	ListenAddr  string
	AgentSecret string
	TokenSecret string
	IdleTimeout time.Duration
}

type Server struct {
	cfg ServerConfig

	connSeq   atomic.Uint64
	streamSeq atomic.Uint64

	mu            sync.RWMutex
	agents        map[string]*agentConn
	services      map[string]serviceRegistration
	clientStreams map[string]*streamRoute
	agentStreams  map[string]*streamRoute
}

type agentConn struct {
	id     string
	connID uint64
	conn   net.Conn
	send   chan protocol.Frame
	done   chan struct{}
	once   sync.Once
}

type clientConn struct {
	connID uint64
	conn   net.Conn
	send   chan protocol.Frame
	done   chan struct{}
	once   sync.Once

	claims auth.TokenClaims

	mu     sync.Mutex
	active map[uint32]struct{}
}

type serviceRegistration struct {
	AgentID string
	Service protocol.Service
}

type streamRoute struct {
	client         *clientConn
	agent          *agentConn
	clientStreamID uint32
	agentStreamID  uint32
	serviceID      string
}

type Snapshot struct {
	Agents        []AgentSnapshot   `json:"agents"`
	Services      []ServiceSnapshot `json:"services"`
	ActiveStreams int               `json:"active_streams"`
}

type AgentSnapshot struct {
	AgentID      string `json:"agent_id"`
	ServiceCount int    `json:"service_count"`
}

type ServiceSnapshot struct {
	AgentID   string `json:"agent_id"`
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	LocalHost string `json:"local_host"`
	LocalPort int    `json:"local_port"`
	Online    bool   `json:"online"`
}

func NewServer(cfg ServerConfig) *Server {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":9000"
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 45 * time.Second
	}

	return &Server{
		cfg:           cfg,
		agents:        make(map[string]*agentConn),
		services:      make(map[string]serviceRegistration),
		clientStreams: make(map[string]*streamRoute),
		agentStreams:  make(map[string]*streamRoute),
	}
}

func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return err
	}

	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	connID := s.connSeq.Add(1)
	if err := conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout)); err != nil {
		log.Printf("conn=%d set deadline: %v", connID, err)
	}

	helloFrame, err := protocol.ReadFrame(conn)
	if err != nil {
		conn.Close()
		return
	}
	if err := protocol.ExpectType(helloFrame, protocol.MsgHello); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}

	var hello protocol.Hello
	if err := protocol.DecodeJSON(helloFrame, &hello); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}
	if hello.Version != protocol.Version {
		s.writeError(conn, 0, protocol.ErrProtocolMismatch, "unsupported protocol version")
		conn.Close()
		return
	}

	authFrame, err := protocol.ReadFrame(conn)
	if err != nil {
		conn.Close()
		return
	}
	if err := protocol.ExpectType(authFrame, protocol.MsgAuth); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}

	var authMsg protocol.Auth
	if err := protocol.DecodeJSON(authFrame, &authMsg); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}

	switch hello.Role {
	case protocol.RoleAgent:
		s.handleAgent(connID, conn, authMsg)
	case protocol.RoleClient:
		s.handleClient(connID, conn, authMsg)
	default:
		s.writeError(conn, 0, protocol.ErrProtocolMismatch, "unknown role")
		conn.Close()
	}
}

func (s *Server) handleAgent(connID uint64, conn net.Conn, authMsg protocol.Auth) {
	if authMsg.AgentID == "" || authMsg.Secret == "" || authMsg.Secret != s.cfg.AgentSecret {
		s.writeError(conn, 0, protocol.ErrAuthFailed, "invalid agent credentials")
		conn.Close()
		return
	}

	registerFrame, err := protocol.ReadFrame(conn)
	if err != nil {
		conn.Close()
		return
	}
	if err := protocol.ExpectType(registerFrame, protocol.MsgRegisterAgent); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}

	var reg protocol.RegisterAgent
	if err := protocol.DecodeJSON(registerFrame, &reg); err != nil {
		s.writeProtocolError(conn, 0, err)
		conn.Close()
		return
	}
	if reg.AgentID == "" || reg.AgentID != authMsg.AgentID {
		s.writeError(conn, 0, protocol.ErrAuthFailed, "agent id mismatch")
		conn.Close()
		return
	}

	agent := &agentConn{
		id:     reg.AgentID,
		connID: connID,
		conn:   conn,
		send:   make(chan protocol.Frame, 256),
		done:   make(chan struct{}),
	}

	s.mu.Lock()
	if existing := s.agents[agent.id]; existing != nil {
		existing.close()
	}
	s.agents[agent.id] = agent
	s.mu.Unlock()

	log.Printf("agent registered id=%s conn=%d", agent.id, connID)

	go s.writeLoop(agent.connID, agent.conn, agent.send, agent.done)
	s.readAgentLoop(agent)
}

func (s *Server) handleClient(connID uint64, conn net.Conn, authMsg protocol.Auth) {
	if authMsg.Token == "" {
		s.writeError(conn, 0, protocol.ErrAuthFailed, "missing client token")
		conn.Close()
		return
	}

	claims, err := auth.Parse(authMsg.Token, s.cfg.TokenSecret)
	if err != nil {
		code := protocol.ErrAuthFailed
		if err.Error() == "token expired" {
			code = protocol.ErrTokenExpired
		}
		s.writeError(conn, 0, code, err.Error())
		conn.Close()
		return
	}

	client := &clientConn{
		connID: connID,
		conn:   conn,
		send:   make(chan protocol.Frame, 256),
		done:   make(chan struct{}),
		claims: claims,
		active: make(map[uint32]struct{}),
	}

	log.Printf("client connected conn=%d service=%s subject=%s", connID, claims.ServiceID, claims.Subject)

	go s.writeLoop(client.connID, client.conn, client.send, client.done)
	s.readClientLoop(client)
}

func (s *Server) readAgentLoop(agent *agentConn) {
	defer s.cleanupAgent(agent)

	for {
		if err := agent.conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout)); err != nil {
			log.Printf("agent=%s set deadline: %v", agent.id, err)
		}
		frame, err := protocol.ReadFrame(agent.conn)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
				log.Printf("agent=%s read error: %v", agent.id, err)
			}
			return
		}

		switch frame.Type {
		case protocol.MsgDeclareService:
			var decl protocol.DeclareService
			if err := protocol.DecodeJSON(frame, &decl); err != nil {
				s.sendAgentError(agent, frame.StreamID, protocol.ErrProtocolMismatch, err.Error())
				continue
			}
			decl.Service.Enabled = true
			s.mu.Lock()
			s.services[decl.Service.ServiceID] = serviceRegistration{AgentID: agent.id, Service: decl.Service}
			s.mu.Unlock()
			log.Printf("agent=%s declared service=%s target=%s:%d", agent.id, decl.Service.ServiceID, decl.Service.LocalHost, decl.Service.LocalPort)
		case protocol.MsgStreamData:
			route := s.routeByAgent(agent.id, frame.StreamID)
			if route == nil {
				continue
			}
			_ = route.client.sendFrame(protocol.Frame{Type: protocol.MsgStreamData, StreamID: route.clientStreamID, Payload: frame.Payload})
		case protocol.MsgStreamClose:
			route := s.routeByAgent(agent.id, frame.StreamID)
			if route == nil {
				continue
			}
			_ = route.client.sendFrame(protocol.Frame{Type: protocol.MsgStreamClose, StreamID: route.clientStreamID})
			s.dropRoute(route)
		case protocol.MsgError:
			route := s.routeByAgent(agent.id, frame.StreamID)
			if route == nil {
				continue
			}
			_ = route.client.sendFrame(protocol.Frame{Type: protocol.MsgError, StreamID: route.clientStreamID, Payload: frame.Payload})
			s.dropRoute(route)
		case protocol.MsgPing:
			_ = agent.sendFrame(protocol.Frame{Type: protocol.MsgPong})
		case protocol.MsgPong:
		default:
			s.sendAgentError(agent, frame.StreamID, protocol.ErrProtocolMismatch, fmt.Sprintf("unexpected agent message %d", frame.Type))
		}
	}
}

func (s *Server) readClientLoop(client *clientConn) {
	defer s.cleanupClient(client)

	for {
		if err := client.conn.SetReadDeadline(time.Now().Add(s.cfg.IdleTimeout)); err != nil {
			log.Printf("client=%d set deadline: %v", client.connID, err)
		}
		frame, err := protocol.ReadFrame(client.conn)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.EOF) {
				log.Printf("client=%d read error: %v", client.connID, err)
			}
			return
		}

		switch frame.Type {
		case protocol.MsgOpenStream:
			if err := s.openClientStream(client, frame); err != nil {
				s.sendClientError(client, frame.StreamID, protocol.ErrServiceNotFound, err.Error())
			}
		case protocol.MsgStreamData:
			route := s.routeByClient(client.connID, frame.StreamID)
			if route == nil {
				continue
			}
			_ = route.agent.sendFrame(protocol.Frame{Type: protocol.MsgStreamData, StreamID: route.agentStreamID, Payload: frame.Payload})
		case protocol.MsgStreamClose:
			route := s.routeByClient(client.connID, frame.StreamID)
			if route == nil {
				continue
			}
			_ = route.agent.sendFrame(protocol.Frame{Type: protocol.MsgStreamClose, StreamID: route.agentStreamID})
			s.dropRoute(route)
		case protocol.MsgPing:
			_ = client.sendFrame(protocol.Frame{Type: protocol.MsgPong})
		case protocol.MsgPong:
		default:
			s.sendClientError(client, frame.StreamID, protocol.ErrProtocolMismatch, fmt.Sprintf("unexpected client message %d", frame.Type))
		}
	}
}

func (s *Server) openClientStream(client *clientConn, frame protocol.Frame) error {
	var req protocol.OpenStream
	if err := protocol.DecodeJSON(frame, &req); err != nil {
		return err
	}

	serviceID := req.ServiceID
	if serviceID == "" {
		serviceID = client.claims.ServiceID
	}
	if serviceID != client.claims.ServiceID {
		s.sendClientError(client, frame.StreamID, protocol.ErrAuthFailed, "token does not allow the requested service")
		return nil
	}

	client.mu.Lock()
	if client.claims.MaxConnections > 0 && len(client.active) >= client.claims.MaxConnections {
		client.mu.Unlock()
		s.sendClientError(client, frame.StreamID, protocol.ErrStreamLimitExceeded, "concurrent stream limit reached")
		return nil
	}
	client.active[frame.StreamID] = struct{}{}
	client.mu.Unlock()

	s.mu.RLock()
	service, ok := s.services[serviceID]
	agent := s.agents[service.AgentID]
	s.mu.RUnlock()
	if !ok || agent == nil {
		client.mu.Lock()
		delete(client.active, frame.StreamID)
		client.mu.Unlock()
		return fmt.Errorf("service %s is offline", serviceID)
	}

	agentStreamID := uint32(s.streamSeq.Add(1))
	route := &streamRoute{
		client:         client,
		agent:          agent,
		clientStreamID: frame.StreamID,
		agentStreamID:  agentStreamID,
		serviceID:      serviceID,
	}

	s.mu.Lock()
	s.clientStreams[clientKey(client.connID, frame.StreamID)] = route
	s.agentStreams[agentKey(agent.id, agentStreamID)] = route
	s.mu.Unlock()

	payload, err := protocol.EncodeJSON(protocol.OpenStream{ServiceID: serviceID})
	if err != nil {
		s.dropRoute(route)
		return err
	}
	if err := agent.sendFrame(protocol.Frame{Type: protocol.MsgOpenStream, StreamID: agentStreamID, Payload: payload}); err != nil {
		s.dropRoute(route)
		return err
	}
	return nil
}

func (s *Server) routeByClient(connID uint64, streamID uint32) *streamRoute {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.clientStreams[clientKey(connID, streamID)]
}

func (s *Server) routeByAgent(agentID string, streamID uint32) *streamRoute {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agentStreams[agentKey(agentID, streamID)]
}

func (s *Server) dropRoute(route *streamRoute) {
	s.mu.Lock()
	delete(s.clientStreams, clientKey(route.client.connID, route.clientStreamID))
	delete(s.agentStreams, agentKey(route.agent.id, route.agentStreamID))
	s.mu.Unlock()

	route.client.mu.Lock()
	delete(route.client.active, route.clientStreamID)
	route.client.mu.Unlock()
}

func (s *Server) cleanupAgent(agent *agentConn) {
	agent.close()

	s.mu.Lock()
	if current := s.agents[agent.id]; current == agent {
		delete(s.agents, agent.id)
	}
	for serviceID, reg := range s.services {
		if reg.AgentID == agent.id {
			delete(s.services, serviceID)
		}
	}

	var routes []*streamRoute
	for key, route := range s.agentStreams {
		if route.agent == agent {
			routes = append(routes, route)
			delete(s.agentStreams, key)
			delete(s.clientStreams, clientKey(route.client.connID, route.clientStreamID))
		}
	}
	s.mu.Unlock()

	for _, route := range routes {
		route.client.mu.Lock()
		delete(route.client.active, route.clientStreamID)
		route.client.mu.Unlock()
		_ = route.client.sendFrame(protocol.Frame{
			Type:     protocol.MsgError,
			StreamID: route.clientStreamID,
			Payload:  mustJSON(protocol.ErrorMessage{Code: protocol.ErrAgentOffline, Message: "agent disconnected"}),
		})
		_ = route.client.sendFrame(protocol.Frame{Type: protocol.MsgStreamClose, StreamID: route.clientStreamID})
	}

	log.Printf("agent disconnected id=%s conn=%d", agent.id, agent.connID)
}

func (s *Server) cleanupClient(client *clientConn) {
	client.close()

	s.mu.Lock()
	var routes []*streamRoute
	for key, route := range s.clientStreams {
		if route.client == client {
			routes = append(routes, route)
			delete(s.clientStreams, key)
			delete(s.agentStreams, agentKey(route.agent.id, route.agentStreamID))
		}
	}
	s.mu.Unlock()

	for _, route := range routes {
		_ = route.agent.sendFrame(protocol.Frame{Type: protocol.MsgStreamClose, StreamID: route.agentStreamID})
	}

	log.Printf("client disconnected conn=%d", client.connID)
}

func (s *Server) writeLoop(connID uint64, conn net.Conn, ch <-chan protocol.Frame, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case frame := <-ch:
			if err := protocol.WriteFrame(conn, frame); err != nil {
				log.Printf("conn=%d write error: %v", connID, err)
				_ = conn.Close()
				return
			}
		}
	}
}

func (a *agentConn) close() {
	a.once.Do(func() {
		close(a.done)
		_ = a.conn.Close()
	})
}

func (a *agentConn) sendFrame(frame protocol.Frame) error {
	select {
	case <-a.done:
		return net.ErrClosed
	case a.send <- frame:
		return nil
	}
}

func (c *clientConn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *clientConn) sendFrame(frame protocol.Frame) error {
	select {
	case <-c.done:
		return net.ErrClosed
	case c.send <- frame:
		return nil
	}
}

func (s *Server) sendAgentError(agent *agentConn, streamID uint32, code, message string) {
	_ = agent.sendFrame(protocol.Frame{
		Type:     protocol.MsgError,
		StreamID: streamID,
		Payload:  mustJSON(protocol.ErrorMessage{Code: code, Message: message}),
	})
}

func (s *Server) sendClientError(client *clientConn, streamID uint32, code, message string) {
	_ = client.sendFrame(protocol.Frame{
		Type:     protocol.MsgError,
		StreamID: streamID,
		Payload:  mustJSON(protocol.ErrorMessage{Code: code, Message: message}),
	})
}

func (s *Server) writeError(conn net.Conn, streamID uint32, code, message string) {
	_ = protocol.WriteFrame(conn, protocol.Frame{
		Type:     protocol.MsgError,
		StreamID: streamID,
		Payload:  mustJSON(protocol.ErrorMessage{Code: code, Message: message}),
	})
}

func (s *Server) writeProtocolError(conn net.Conn, streamID uint32, err error) {
	s.writeError(conn, streamID, protocol.ErrProtocolMismatch, err.Error())
}

func mustJSON(v any) []byte {
	payload, _ := protocol.EncodeJSON(v)
	return payload
}

func clientKey(connID uint64, streamID uint32) string {
	return fmt.Sprintf("%d:%d", connID, streamID)
}

func agentKey(agentID string, streamID uint32) string {
	return fmt.Sprintf("%s:%d", agentID, streamID)
}

func (s *Server) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	agentServiceCount := make(map[string]int, len(s.agents))
	for _, service := range s.services {
		agentServiceCount[service.AgentID]++
	}

	agents := make([]AgentSnapshot, 0, len(s.agents))
	for agentID := range s.agents {
		agents = append(agents, AgentSnapshot{
			AgentID:      agentID,
			ServiceCount: agentServiceCount[agentID],
		})
	}
	sort.Slice(agents, func(i, j int) bool {
		return agents[i].AgentID < agents[j].AgentID
	})

	services := make([]ServiceSnapshot, 0, len(s.services))
	for _, reg := range s.services {
		services = append(services, ServiceSnapshot{
			AgentID:   reg.AgentID,
			ServiceID: reg.Service.ServiceID,
			Name:      reg.Service.Name,
			LocalHost: reg.Service.LocalHost,
			LocalPort: reg.Service.LocalPort,
			Online:    true,
		})
	}
	sort.Slice(services, func(i, j int) bool {
		if services[i].AgentID == services[j].AgentID {
			return services[i].ServiceID < services[j].ServiceID
		}
		return services[i].AgentID < services[j].AgentID
	})

	return Snapshot{
		Agents:        agents,
		Services:      services,
		ActiveStreams: len(s.clientStreams),
	}
}
