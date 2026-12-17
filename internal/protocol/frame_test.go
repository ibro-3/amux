package protocol

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		frame Frame
	}{
		{"hello", Frame{Type: TypeHello, Payload: []byte(`{"min":1}`)}},
		{"json", Frame{Type: TypeJSON, Payload: []byte(`{"id":1}`)}},
		{"event", Frame{Type: TypeEvent, Payload: []byte(`{"kind":"status.changed"}`)}},
		{"data", Frame{Type: TypeData, Payload: []byte{0x01}}},
		{"empty payload", Frame{Type: TypeAck}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteFrame(&buf, tc.frame); err != nil {
				t.Fatalf("WriteFrame: %v", err)
			}

			got, err := ReadFrame(&buf)
			if err != nil {
				t.Fatalf("ReadFrame: %v", err)
			}
			if got.Type != tc.frame.Type {
				t.Errorf("type = %v, want %v", got.Type, tc.frame.Type)
			}
			if !bytes.Equal(got.Payload, tc.frame.Payload) {
				t.Errorf("payload = %q, want %q", got.Payload, tc.frame.Payload)
			}
		})
	}
}

func TestReadFrameRejects(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want error
	}{
		{"zero length", []byte{0, 0, 0, 0}, ErrEmptyFrame},
		{"oversized length", []byte{0, 0x10, 0, 1}, ErrFrameTooLarge},
		{"truncated header", []byte{0, 0}, io.ErrUnexpectedEOF},
		{"truncated payload", []byte{0, 0, 0, 3, byte(TypeJSON)}, io.ErrUnexpectedEOF},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadFrame(bytes.NewReader(tc.raw))
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestWriteFrameRejectsOversized(t *testing.T) {
	f := Frame{Type: TypeData, Payload: make([]byte, MaxFrameSize)}

	var buf bytes.Buffer
	err := WriteFrame(&buf, f)
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Errorf("err = %v, want %v", err, ErrFrameTooLarge)
	}
	if buf.Len() != 0 {
		t.Errorf("oversized frame wrote %d bytes, want 0", buf.Len())
	}
}

func TestFrameAtMaxSize(t *testing.T) {
	f := Frame{Type: TypeData, Payload: make([]byte, MaxFrameSize-1)}

	var buf bytes.Buffer
	if err := WriteFrame(&buf, f); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	got, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if len(got.Payload) != MaxFrameSize-1 {
		t.Errorf("payload length = %d, want %d", len(got.Payload), MaxFrameSize-1)
	}
}
