package protocol

import (
	"bytes"
	"testing"
)

func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{0, 0, 0, 2, byte(TypeHello), '{'})
	f.Add([]byte{0, 0, 0, 1, byte(TypeAck)})
	f.Add([]byte{0, 0, 0, 0})
	f.Add([]byte{0, 0x10, 0, 1, byte(TypeData)})

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, err := ReadFrame(bytes.NewReader(data))
		if err != nil {
			return
		}

		var buf bytes.Buffer
		if err := WriteFrame(&buf, frame); err != nil {
			t.Fatalf("WriteFrame on decoded frame: %v", err)
		}
		again, err := ReadFrame(&buf)
		if err != nil {
			t.Fatalf("ReadFrame after re-encode: %v", err)
		}
		if again.Type != frame.Type || !bytes.Equal(again.Payload, frame.Payload) {
			t.Fatalf("round trip mismatch: got %v/%q, want %v/%q", again.Type, again.Payload, frame.Type, frame.Payload)
		}
	})
}
