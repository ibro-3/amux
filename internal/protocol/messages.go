package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

// ProtocolVersion is the current wire protocol version.
const ProtocolVersion = 1

// SessionIDLen is the fixed length of a session identifier.
const SessionIDLen = 16

// MaxDataSize is the largest PTY byte chunk a single DATA frame may carry.
const MaxDataSize = 32 << 10

const (
	subscriptionSize = 1 + 2 + SessionIDLen
	seqSize          = 8
)

// Hello is exchanged once per connection before any other frame.
type Hello struct {
	Min   int    `json:"min"`
	Max   int    `json:"max"`
	Build string `json:"build"`
}

// Negotiate returns the highest protocol version both sides support.
func (h Hello) Negotiate() (int, error) {
	if h.Min > h.Max || h.Min < 1 {
		return 0, fmt.Errorf("protocol: invalid version range [%d,%d]", h.Min, h.Max)
	}
	low := max(h.Min, ProtocolVersion)
	high := min(h.Max, ProtocolVersion)
	if low > high {
		return 0, fmt.Errorf("protocol: no shared version: peer [%d,%d], local %d", h.Min, h.Max, ProtocolVersion)
	}
	return low, nil
}

// WriteHello writes a HELLO frame to w.
func WriteHello(w io.Writer, h Hello) error {
	payload, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("protocol: marshal hello: %w", err)
	}
	return WriteFrame(w, Frame{Type: TypeHello, Payload: payload})
}

// ReadHello decodes a HELLO frame.
func ReadHello(f Frame) (Hello, error) {
	if f.Type != TypeHello {
		return Hello{}, fmt.Errorf("protocol: hello: %w", ErrWrongFrameType)
	}
	var h Hello
	if err := json.Unmarshal(f.Payload, &h); err != nil {
		return Hello{}, fmt.Errorf("protocol: decode hello: %w", err)
	}
	return h, nil
}

// SubscriptionKind identifies what a DATA/ACK stream carries.
type SubscriptionKind byte

const (
	// KindUnknown is the zero value and never valid on the wire.
	KindUnknown SubscriptionKind = iota
	// KindPreview streams rendered grid updates for the sidebar preview.
	KindPreview
	// KindViewer streams rendered grid updates for a read-only attach.
	KindViewer
	// KindAttach streams raw PTY bytes for a passthrough attach.
	KindAttach
)

func (k SubscriptionKind) String() string {
	switch k {
	case KindPreview:
		return "preview"
	case KindViewer:
		return "viewer"
	case KindAttach:
		return "attach"
	default:
		return fmt.Sprintf("subscription-kind(%d)", byte(k))
	}
}

// Subscription identifies one DATA/ACK stream: a kind, a stream number and
// the session it belongs to.
type Subscription struct {
	Kind    SubscriptionKind
	Stream  uint16
	Session [SessionIDLen]byte
}

func encodeSubscription(s Subscription) []byte {
	buf := make([]byte, subscriptionSize)
	buf[0] = byte(s.Kind)
	binary.BigEndian.PutUint16(buf[1:3], s.Stream)
	copy(buf[3:], s.Session[:])
	return buf
}

func decodeSubscription(buf []byte) (Subscription, error) {
	if len(buf) < subscriptionSize {
		return Subscription{}, fmt.Errorf("protocol: short subscription: %d bytes", len(buf))
	}
	var s Subscription
	s.Kind = SubscriptionKind(buf[0])
	if s.Kind == KindUnknown || s.Kind > KindAttach {
		return Subscription{}, fmt.Errorf("protocol: invalid subscription kind %d", buf[0])
	}
	s.Stream = binary.BigEndian.Uint16(buf[1:3])
	copy(s.Session[:], buf[3:subscriptionSize])
	return s, nil
}

// Data is one chunk of a subscription's stream: raw bytes tagged with the
// subscription and the stream sequence number of their first byte.
type Data struct {
	Sub   Subscription
	Seq   uint64
	Bytes []byte
}

// DataFrame encodes d as a DATA frame.
func DataFrame(d Data) (Frame, error) {
	if len(d.Bytes) > MaxDataSize {
		return Frame{}, fmt.Errorf("protocol: write %d data bytes (max %d): %w", len(d.Bytes), MaxDataSize, ErrDataTooLarge)
	}
	payload := make([]byte, subscriptionSize+seqSize+len(d.Bytes))
	copy(payload, encodeSubscription(d.Sub))
	binary.BigEndian.PutUint64(payload[subscriptionSize:], d.Seq)
	copy(payload[subscriptionSize+seqSize:], d.Bytes)
	return Frame{Type: TypeData, Payload: payload}, nil
}

// WriteData writes a DATA frame to w.
func WriteData(w io.Writer, d Data) error {
	f, err := DataFrame(d)
	if err != nil {
		return err
	}
	return WriteFrame(w, f)
}

// ReadData decodes a DATA frame.
func ReadData(f Frame) (Data, error) {
	if f.Type != TypeData {
		return Data{}, fmt.Errorf("protocol: data: %w", ErrWrongFrameType)
	}
	if len(f.Payload) < subscriptionSize+seqSize {
		return Data{}, fmt.Errorf("protocol: short data frame: %d bytes", len(f.Payload))
	}
	sub, err := decodeSubscription(f.Payload)
	if err != nil {
		return Data{}, err
	}
	return Data{
		Sub:   sub,
		Seq:   binary.BigEndian.Uint64(f.Payload[subscriptionSize:]),
		Bytes: f.Payload[subscriptionSize+seqSize:],
	}, nil
}

// Ack acknowledges all bytes of a subscription's stream below Seq (an
// exclusive bound: Seq is the sequence number of the next unread byte).
type Ack struct {
	Sub Subscription
	Seq uint64
}

// AckFrame encodes a as an ACK frame.
func AckFrame(a Ack) Frame {
	payload := make([]byte, subscriptionSize+seqSize)
	copy(payload, encodeSubscription(a.Sub))
	binary.BigEndian.PutUint64(payload[subscriptionSize:], a.Seq)
	return Frame{Type: TypeAck, Payload: payload}
}

// WriteAck writes an ACK frame to w.
func WriteAck(w io.Writer, a Ack) error {
	return WriteFrame(w, AckFrame(a))
}

// ReadAck decodes an ACK frame.
func ReadAck(f Frame) (Ack, error) {
	if f.Type != TypeAck {
		return Ack{}, fmt.Errorf("protocol: ack: %w", ErrWrongFrameType)
	}
	if len(f.Payload) != subscriptionSize+seqSize {
		return Ack{}, fmt.Errorf("protocol: ack frame has %d bytes, want %d", len(f.Payload), subscriptionSize+seqSize)
	}
	sub, err := decodeSubscription(f.Payload)
	if err != nil {
		return Ack{}, err
	}
	return Ack{Sub: sub, Seq: binary.BigEndian.Uint64(f.Payload[subscriptionSize:])}, nil
}

// Request is a client-to-daemon method call.
type Request struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response answers a Request. Exactly one of Result or Error is set.
type Response struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is the structured error carried by a Response or an ERROR frame.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Event is a daemon broadcast, appended to events.jsonl and forwarded to
// subscribed clients.
type Event struct {
	Session string          `json:"session"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// WriteJSON writes v as JSON into a frame of the given type.
func WriteJSON(w io.Writer, frameType FrameType, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("protocol: marshal %T: %w", v, err)
	}
	return WriteFrame(w, Frame{Type: frameType, Payload: payload})
}

// ReadJSON decodes a frame's payload into T.
func ReadJSON[T any](f Frame) (T, error) {
	var v T
	if err := json.Unmarshal(f.Payload, &v); err != nil {
		return v, fmt.Errorf("protocol: decode %T: %w", v, err)
	}
	return v, nil
}
