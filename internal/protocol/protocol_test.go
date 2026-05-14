package protocol

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	src := Frame{Type: MsgStreamData, StreamID: 42, Payload: []byte("hello")}

	var buf bytes.Buffer
	if err := WriteFrame(&buf, src); err != nil {
		t.Fatalf("write frame: %v", err)
	}

	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if got.Type != src.Type || got.StreamID != src.StreamID || string(got.Payload) != string(src.Payload) {
		t.Fatalf("unexpected frame: %#v", got)
	}
}
