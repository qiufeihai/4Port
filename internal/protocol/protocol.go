package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const (
	Version    = 1
	headerSize = 9
)

type MessageType uint8

const (
	MsgHello MessageType = iota + 1
	MsgAuth
	MsgRegisterAgent
	MsgDeclareService
	MsgOpenStream
	MsgStreamData
	MsgStreamClose
	MsgPing
	MsgPong
	MsgError
)

const (
	RoleAgent  = "agent"
	RoleClient = "client"
)

const (
	ErrAuthFailed          = "ERR_AUTH_FAILED"
	ErrTokenExpired        = "ERR_TOKEN_EXPIRED"
	ErrTokenRevoked        = "ERR_TOKEN_REVOKED"
	ErrServiceNotFound     = "ERR_SERVICE_NOT_FOUND"
	ErrAgentOffline        = "ERR_AGENT_OFFLINE"
	ErrLocalDialFailed     = "ERR_LOCAL_DIAL_FAILED"
	ErrStreamLimitExceeded = "ERR_STREAM_LIMIT_EXCEEDED"
	ErrProtocolMismatch    = "ERR_PROTOCOL_MISMATCH"
)

type Frame struct {
	Type     MessageType
	StreamID uint32
	Payload  []byte
}

type Hello struct {
	Version int    `json:"version"`
	Role    string `json:"role"`
}

type Auth struct {
	AgentID string `json:"agent_id,omitempty"`
	Secret  string `json:"secret,omitempty"`
	Token   string `json:"token,omitempty"`
}

type RegisterAgent struct {
	AgentID string `json:"agent_id"`
}

type Service struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	LocalHost string `json:"local_host"`
	LocalPort int    `json:"local_port"`
	Enabled   bool   `json:"enabled"`
}

type DeclareService struct {
	Service Service `json:"service"`
}

type OpenStream struct {
	ServiceID string `json:"service_id,omitempty"`
}

type ErrorMessage struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func WriteFrame(w io.Writer, frame Frame) error {
	header := make([]byte, headerSize)
	header[0] = byte(frame.Type)
	binary.BigEndian.PutUint32(header[1:5], frame.StreamID)
	binary.BigEndian.PutUint32(header[5:9], uint32(len(frame.Payload)))

	if _, err := w.Write(header); err != nil {
		return err
	}
	if len(frame.Payload) == 0 {
		return nil
	}
	_, err := w.Write(frame.Payload)
	return err
}

func ReadFrame(r io.Reader) (Frame, error) {
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(r, header); err != nil {
		return Frame{}, err
	}

	length := binary.BigEndian.Uint32(header[5:9])
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return Frame{}, err
		}
	}

	return Frame{
		Type:     MessageType(header[0]),
		StreamID: binary.BigEndian.Uint32(header[1:5]),
		Payload:  payload,
	}, nil
}

func EncodeJSON(v any) ([]byte, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func WriteJSON(w io.Writer, msgType MessageType, streamID uint32, v any) error {
	payload, err := EncodeJSON(v)
	if err != nil {
		return err
	}
	return WriteFrame(w, Frame{Type: msgType, StreamID: streamID, Payload: payload})
}

func DecodeJSON(frame Frame, v any) error {
	if len(frame.Payload) == 0 {
		return nil
	}
	return json.Unmarshal(frame.Payload, v)
}

func ExpectType(frame Frame, want MessageType) error {
	if frame.Type != want {
		return fmt.Errorf("unexpected message type %d, want %d", frame.Type, want)
	}
	return nil
}
