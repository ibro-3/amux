// Package protocol implements the framed client-daemon wire protocol.
package protocol

import (
	"errors"
	"fmt"
	"io"
)

// MaxFrameSize is the largest frame, in bytes, the protocol accepts. The
// length prefix covers the type byte plus the payload.
const MaxFrameSize = 1 << 20

const (
	lengthSize = 4
	headerSize = lengthSize + 1
)

// FrameType identifies the payload carried by a frame.
type FrameType byte

const (
	// TypeUnknown is the zero value and never valid on the wire.
	TypeUnknown FrameType = iota
	// TypeHello carries a Hello payload for version negotiation.
	TypeHello
	// TypeJSON carries a Request, Response or Error envelope.
	TypeJSON
	// TypeEvent carries an Event payload.
	TypeEvent
	// TypeData carries a Data payload (raw PTY bytes).
	TypeData
	// TypeAck carries an Ack payload for flow control.
	TypeAck
	// TypeError carries a protocol Error, usually right before the
	// connection is closed.
	TypeError
)

func (t FrameType) String() string {
	switch t {
	case TypeHello:
		return "hello"
	case TypeJSON:
		return "json"
	case TypeEvent:
		return "event"
	case TypeData:
		return "data"
	case TypeAck:
		return "ack"
	case TypeError:
		return "error"
	default:
		return fmt.Sprintf("frame-type(%d)", byte(t))
	}
}

var (
	// ErrEmptyFrame is returned when a frame's length prefix is zero.
	ErrEmptyFrame = errors.New("protocol: empty frame")
	// ErrFrameTooLarge is returned when a frame exceeds MaxFrameSize.
	ErrFrameTooLarge = errors.New("protocol: frame too large")
	// ErrWrongFrameType is returned when a frame carries the wrong type for
	// the payload being decoded.
	ErrWrongFrameType = errors.New("protocol: wrong frame type")
	// ErrDataTooLarge is returned when a DATA frame exceeds MaxDataSize.
	ErrDataTooLarge = errors.New("protocol: data too large")
)

// Frame is one wire message: a type byte plus an opaque payload.
type Frame struct {
	Type    FrameType
	Payload []byte
}

// WriteFrame encodes f and writes it to w. Nothing is written when the frame
// is too large.
func WriteFrame(w io.Writer, f Frame) error {
	size := 1 + len(f.Payload)
	if size > MaxFrameSize {
		return fmt.Errorf("protocol: write %s frame of %d bytes: %w", f.Type, size, ErrFrameTooLarge)
	}

	header := [headerSize]byte{
		byte(size >> 24),
		byte(size >> 16),
		byte(size >> 8),
		byte(size),
		byte(f.Type),
	}
	if _, err := w.Write(header[:]); err != nil {
		return fmt.Errorf("protocol: write header: %w", err)
	}
	if len(f.Payload) > 0 {
		if _, err := w.Write(f.Payload); err != nil {
			return fmt.Errorf("protocol: write payload: %w", err)
		}
	}
	return nil
}

// ReadFrame reads and validates one frame from r.
func ReadFrame(r io.Reader) (Frame, error) {
	var lengthBuf [lengthSize]byte
	if _, err := io.ReadFull(r, lengthBuf[:]); err != nil {
		return Frame{}, err
	}

	size := int(lengthBuf[0])<<24 | int(lengthBuf[1])<<16 | int(lengthBuf[2])<<8 | int(lengthBuf[3])
	switch {
	case size == 0:
		return Frame{}, ErrEmptyFrame
	case size > MaxFrameSize:
		return Frame{}, fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, size)
	}

	var typeBuf [1]byte
	if _, err := io.ReadFull(r, typeBuf[:]); err != nil {
		return Frame{}, fmt.Errorf("protocol: read type: %w", unexpectedEOF(err))
	}

	payload := make([]byte, size-1)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, fmt.Errorf("protocol: read payload: %w", unexpectedEOF(err))
	}
	return Frame{Type: FrameType(typeBuf[0]), Payload: payload}, nil
}

// unexpectedEOF normalizes a clean EOF inside a frame into
// io.ErrUnexpectedEOF so callers can tell truncation from a closed stream.
func unexpectedEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
