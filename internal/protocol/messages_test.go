package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func testSubscription() Subscription {
	sub := Subscription{Kind: KindAttach, Stream: 7}
	for i := range sub.Session {
		sub.Session[i] = byte(i)
	}
	return sub
}

func TestSubscriptionRoundTrip(t *testing.T) {
	sub := testSubscription()

	got, err := decodeSubscription(encodeSubscription(sub))
	if err != nil {
		t.Fatalf("decodeSubscription: %v", err)
	}
	if got != sub {
		t.Errorf("subscription = %+v, want %+v", got, sub)
	}
}

func TestDataRoundTrip(t *testing.T) {
	d := Data{Sub: testSubscription(), Seq: 42, Bytes: []byte("hello\x1b[0m")}

	var buf bytes.Buffer
	if err := WriteData(&buf, d); err != nil {
		t.Fatalf("WriteData: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	got, err := ReadData(f)
	if err != nil {
		t.Fatalf("ReadData: %v", err)
	}
	if got.Sub != d.Sub || got.Seq != d.Seq || !bytes.Equal(got.Bytes, d.Bytes) {
		t.Errorf("data = %+v, want %+v", got, d)
	}
}

func TestDataTooLarge(t *testing.T) {
	d := Data{Sub: testSubscription(), Bytes: make([]byte, MaxDataSize+1)}

	var buf bytes.Buffer
	err := WriteData(&buf, d)
	if !errors.Is(err, ErrDataTooLarge) {
		t.Errorf("err = %v, want %v", err, ErrDataTooLarge)
	}
}

func TestReadDataRejectsWrongType(t *testing.T) {
	_, err := ReadData(Frame{Type: TypeJSON})
	if !errors.Is(err, ErrWrongFrameType) {
		t.Errorf("err = %v, want %v", err, ErrWrongFrameType)
	}
}

func TestAckRoundTrip(t *testing.T) {
	a := Ack{Sub: testSubscription(), Seq: 99}

	var buf bytes.Buffer
	if err := WriteAck(&buf, a); err != nil {
		t.Fatalf("WriteAck: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	got, err := ReadAck(f)
	if err != nil {
		t.Fatalf("ReadAck: %v", err)
	}
	if got != a {
		t.Errorf("ack = %+v, want %+v", got, a)
	}
}

func TestNegotiate(t *testing.T) {
	cases := []struct {
		name    string
		hello   Hello
		want    int
		wantErr bool
	}{
		{"exact", Hello{Min: ProtocolVersion, Max: ProtocolVersion}, ProtocolVersion, false},
		{"client newer", Hello{Min: ProtocolVersion, Max: ProtocolVersion + 3}, ProtocolVersion, false},
		{"single version", Hello{Min: 1, Max: 1}, 1, false},
		{"no overlap", Hello{Min: ProtocolVersion + 1, Max: ProtocolVersion + 5}, 0, true},
		{"invalid range", Hello{Min: 5, Max: 2}, 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.hello.Negotiate()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Negotiate() = %d, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Negotiate: %v", err)
			}
			if got != tc.want {
				t.Errorf("version = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestHelloRoundTrip(t *testing.T) {
	h := Hello{Min: 1, Max: 3, Build: "dev"}

	var buf bytes.Buffer
	if err := WriteHello(&buf, h); err != nil {
		t.Fatalf("WriteHello: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	got, err := ReadHello(f)
	if err != nil {
		t.Fatalf("ReadHello: %v", err)
	}
	if got != h {
		t.Errorf("hello = %+v, want %+v", got, h)
	}
}

func TestRequestResponseRoundTrip(t *testing.T) {
	req := Request{ID: 3, Method: "session.new", Params: json.RawMessage(`{"agent":"claude"}`)}

	var buf bytes.Buffer
	if err := WriteJSON(&buf, TypeJSON, req); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	got, err := ReadJSON[Request](f)
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if got.ID != req.ID || got.Method != req.Method || !bytes.Equal(got.Params, req.Params) {
		t.Errorf("request = %+v, want %+v", got, req)
	}

	resp := Response{ID: 3, Error: &Error{Code: "not_found", Message: "no such session"}}
	buf.Reset()
	if err := WriteJSON(&buf, TypeJSON, resp); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	f, err = ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	gotResp, err := ReadJSON[Response](f)
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if gotResp.Error == nil || gotResp.Error.Code != "not_found" {
		t.Errorf("response error = %+v, want code not_found", gotResp.Error)
	}
}

func TestEventRoundTrip(t *testing.T) {
	ev := Event{Session: "claude-1", Kind: "status.changed", Payload: json.RawMessage(`{"to":"waiting"}`)}

	var buf bytes.Buffer
	if err := WriteJSON(&buf, TypeEvent, ev); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	f, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	got, err := ReadJSON[Event](f)
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if got.Session != ev.Session || got.Kind != ev.Kind || !bytes.Equal(got.Payload, ev.Payload) {
		t.Errorf("event = %+v, want %+v", got, ev)
	}
}
