package daemon

import (
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/protocol"
)

func testConfig() config.Config {
	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{
		"cat": {Command: "cat"},
	}
	return cfg
}

func startServer(t *testing.T, cfg config.Config) *Server {
	t.Helper()
	s := New(cfg, tempDir(t), "test")
	if err := s.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go s.Serve()
	t.Cleanup(func() { s.Close() })
	return s
}

type testClient struct {
	t      *testing.T
	conn   net.Conn
	nextID uint64
	events []protocol.Event
}

func dialServer(t *testing.T, s *Server) *testClient {
	t.Helper()
	conn, err := net.Dial("unix", s.SocketPath())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	if err := protocol.WriteHello(conn, protocol.Hello{Min: protocol.ProtocolVersion, Max: protocol.ProtocolVersion, Build: "test"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	f, err := protocol.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if _, err := protocol.ReadHello(f); err != nil {
		t.Fatalf("hello reply: %v", err)
	}
	return &testClient{t: t, conn: conn}
}

func (c *testClient) readFrame(timeout time.Duration) protocol.Frame {
	c.t.Helper()
	if err := c.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		c.t.Fatalf("set deadline: %v", err)
	}
	f, err := protocol.ReadFrame(c.conn)
	if err != nil {
		c.t.Fatalf("read frame: %v", err)
	}
	return f
}

func (c *testClient) request(method string, params, result any) {
	c.t.Helper()
	c.nextID++
	raw, err := json.Marshal(params)
	if err != nil {
		c.t.Fatalf("marshal params: %v", err)
	}
	req := protocol.Request{ID: c.nextID, Method: method, Params: raw}
	f, err := frameOf(protocol.TypeJSON, req)
	if err != nil {
		c.t.Fatalf("frame: %v", err)
	}
	if err := protocol.WriteFrame(c.conn, f); err != nil {
		c.t.Fatalf("write request: %v", err)
	}

	for {
		f := c.readFrame(5 * time.Second)
		switch f.Type {
		case protocol.TypeEvent:
			ev, err := protocol.ReadJSON[protocol.Event](f)
			if err != nil {
				c.t.Fatalf("decode event: %v", err)
			}
			c.events = append(c.events, ev)
		case protocol.TypeData:
			d, err := protocol.ReadData(f)
			if err != nil {
				c.t.Fatalf("decode data: %v", err)
			}
			if err := protocol.WriteAck(c.conn, protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))}); err != nil {
				c.t.Fatalf("ack: %v", err)
			}
		case protocol.TypeJSON:
			resp, err := protocol.ReadJSON[protocol.Response](f)
			if err != nil {
				c.t.Fatalf("decode response: %v", err)
			}
			if resp.ID != req.ID {
				continue
			}
			if resp.Error != nil {
				c.t.Fatalf("%s: %v", method, resp.Error)
			}
			if result != nil {
				if err := json.Unmarshal(resp.Result, result); err != nil {
					c.t.Fatalf("decode result: %v", err)
				}
			}
			return
		default:
			c.t.Fatalf("unexpected frame %v", f.Type)
		}
	}
}

func (c *testClient) readData(timeout time.Duration) protocol.Data {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		f := c.readFrame(time.Until(deadline))
		switch f.Type {
		case protocol.TypeEvent:
			ev, err := protocol.ReadJSON[protocol.Event](f)
			if err != nil {
				c.t.Fatalf("decode event: %v", err)
			}
			c.events = append(c.events, ev)
		case protocol.TypeData:
			d, err := protocol.ReadData(f)
			if err != nil {
				c.t.Fatalf("decode data: %v", err)
			}
			return d
		default:
			c.t.Fatalf("unexpected frame %v while waiting for data", f.Type)
		}
	}
}

func (c *testClient) waitEvent(kind string, timeout time.Duration) protocol.Event {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, ev := range c.events {
			if ev.Kind == kind {
				return ev
			}
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("event %q not seen; events: %v", kind, c.events)
		}
		f := c.readFrame(time.Until(deadline))
		switch f.Type {
		case protocol.TypeEvent:
			ev, err := protocol.ReadJSON[protocol.Event](f)
			if err != nil {
				c.t.Fatalf("decode event: %v", err)
			}
			c.events = append(c.events, ev)
		case protocol.TypeData:
			if d, err := protocol.ReadData(f); err == nil {
				protocol.WriteAck(c.conn, protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))})
			}
		}
	}
}

func TestServerEndToEnd(t *testing.T) {
	s := startServer(t, testConfig())
	c := dialServer(t, s)

	var info SessionInfo
	c.request("session.new", newParams{Agent: "cat", Name: "one", Dir: tempDir(t)}, &info)
	if info.Name != "one" || info.Agent != "cat" || info.PID == 0 {
		t.Fatalf("session.new = %+v", info)
	}

	var list []SessionInfo
	c.request("session.list", nil, &list)
	if len(list) != 1 || list[0].Name != "one" {
		t.Fatalf("session.list = %+v", list)
	}

	var sub subscribeResult
	c.request("session.subscribe", subscribeParams{Name: "one", Kind: "attach"}, &sub)
	if sub.Kind != "attach" {
		t.Fatalf("subscribe kind = %q, want attach", sub.Kind)
	}

	c.request("session.input", inputParams{Name: "one", Data: []byte("hello\n")}, nil)

	var out strings.Builder
	for !strings.Contains(out.String(), "hello") {
		d := c.readData(5 * time.Second)
		out.Write(d.Bytes)
		if err := protocol.WriteAck(c.conn, protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))}); err != nil {
			t.Fatalf("ack: %v", err)
		}
	}

	c.request("session.kill", sessionParams{Name: "one"}, nil)
	c.waitEvent("session.removed", 5*time.Second)

	var empty []SessionInfo
	c.request("session.list", nil, &empty)
	if len(empty) != 0 {
		t.Fatalf("session.list after kill = %+v", empty)
	}
}

func TestServerSingleton(t *testing.T) {
	dir := tempDir(t)
	s1 := New(testConfig(), dir, "test")
	if err := s1.Listen(); err != nil {
		t.Fatalf("first Listen: %v", err)
	}
	defer s1.Close()

	s2 := New(testConfig(), dir, "test")
	if err := s2.Listen(); err == nil {
		s2.Close()
		t.Fatal("second daemon acquired the same state dir")
	}
}

func TestHelloVersionMismatch(t *testing.T) {
	s := startServer(t, testConfig())

	conn, err := net.Dial("unix", s.SocketPath())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := protocol.WriteHello(conn, protocol.Hello{Min: 99, Max: 100, Build: "x"}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	f, err := protocol.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if f.Type != protocol.TypeError {
		t.Fatalf("frame = %v, want error", f.Type)
	}
	if _, err := protocol.ReadFrame(conn); err == nil {
		t.Error("connection still open after version mismatch")
	}
}

func TestWriterRole(t *testing.T) {
	s := startServer(t, testConfig())
	c1 := dialServer(t, s)
	c2 := dialServer(t, s)

	c1.request("session.new", newParams{Agent: "cat", Name: "one", Dir: tempDir(t)}, nil)

	var sub1 subscribeResult
	c1.request("session.subscribe", subscribeParams{Name: "one", Kind: "attach"}, &sub1)
	if sub1.Kind != "attach" {
		t.Fatalf("first attach kind = %q, want attach", sub1.Kind)
	}

	var sub2 subscribeResult
	c2.request("session.subscribe", subscribeParams{Name: "one", Kind: "attach"}, &sub2)
	if sub2.Kind != "viewer" {
		t.Fatalf("second attach kind = %q, want viewer", sub2.Kind)
	}

	var sub3 subscribeResult
	c2.request("session.subscribe", subscribeParams{Name: "one", Kind: "attach", Force: true}, &sub3)
	if sub3.Kind != "attach" {
		t.Fatalf("forced attach kind = %q, want attach", sub3.Kind)
	}
	c1.waitEvent("attach.demoted", 5*time.Second)
}

func TestSlowSubscriberDoesNotBlockReader(t *testing.T) {
	s := startServer(t, testConfig())
	s.window = 64
	c := dialServer(t, s)

	c.request("session.new", newParams{Agent: "cat", Name: "one", Dir: tempDir(t)}, nil)
	c.request("session.subscribe", subscribeParams{Name: "one", Kind: "attach"}, nil)

	// More input than the window; no acks are sent, so the subscription must stall.
	// Newline-terminated lines: the canonical input buffer (MAX_CANON) holds
	// only 1024 bytes until a newline on macOS, which would stall the echo.
	line := strings.Repeat("x", 100) + "\n"
	input := []byte(strings.Repeat(line, 41))
	c.request("session.input", inputParams{Name: "one", Data: input}, nil)

	sess, ok := s.session("one")
	if !ok {
		t.Fatal("session disappeared")
	}
	waitEnd := func(want uint64) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, end := sess.Ring().Range()
			if end >= want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("ring end stuck at %d (want >= %d): the reader is blocked by a slow subscriber", end, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// The PTY echoes the input even though the subscription window is full.
	waitEnd(uint64(len(input)))

	// A newline makes cat echo the line back too: the reader must keep
	// going while the subscriber still has not acked.
	c.request("session.input", inputParams{Name: "one", Data: []byte("\n")}, nil)
	waitEnd(uint64(len(input)) + 10)
}

func TestSubscriptionAckValidation(t *testing.T) {
	sub := &subscription{window: 100, stopCh: make(chan struct{}), ackCh: make(chan struct{}, 1)}
	sub.sent = 50

	if err := sub.ack(60); err == nil {
		t.Error("ack beyond sent bytes was accepted")
	}
	if err := sub.ack(20); err != nil {
		t.Fatalf("ack(20): %v", err)
	}
	if err := sub.ack(10); err == nil {
		t.Error("ack regression was accepted")
	}
	if err := sub.ack(50); err != nil {
		t.Fatalf("ack(50): %v", err)
	}
}
