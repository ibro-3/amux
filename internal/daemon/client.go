package daemon

import (
	"fmt"
	"net"
	"sync"

	"github.com/ibro-3/amux/internal/protocol"
)

// client is one connected amux client with separate control and data
// queues. Control frames are never dropped; a client too slow for them is
// disconnected. Data frames are bounded by per-subscription windows.
type client struct {
	srv  *Server
	conn net.Conn

	ctrl chan protocol.Frame
	data chan protocol.Frame
	done chan struct{}

	once sync.Once

	mu   sync.Mutex
	subs map[uint16]*subscription
}

func newClient(srv *Server, conn net.Conn) *client {
	return &client{
		srv:  srv,
		conn: conn,
		ctrl: make(chan protocol.Frame, 256),
		data: make(chan protocol.Frame, 64),
		done: make(chan struct{}),
		subs: make(map[uint16]*subscription),
	}
}

// serve runs the client until the connection ends. The write loop owns the
// connection and closes it after draining queued control frames.
func (c *client) serve() {
	go c.writeLoop()
	c.readLoop()
	c.close()
}

func (c *client) close() {
	c.once.Do(func() {
		close(c.done)

		c.mu.Lock()
		subs := make([]*subscription, 0, len(c.subs))
		for _, sub := range c.subs {
			subs = append(subs, sub)
		}
		c.subs = make(map[uint16]*subscription)
		c.mu.Unlock()

		for _, sub := range subs {
			sub.stop()
		}
		c.srv.removeClient(c)
	})
}

func (c *client) readLoop() {
	negotiated := false
	for {
		f, err := protocol.ReadFrame(c.conn)
		if err != nil {
			return
		}

		if !negotiated {
			if f.Type != protocol.TypeHello {
				c.sendError("protocol_error", "first frame must be hello")
				return
			}
			hello, err := protocol.ReadHello(f)
			if err == nil {
				_, err = hello.Negotiate()
			}
			if err != nil {
				c.sendError("version_mismatch", err.Error())
				return
			}
			reply, err := frameOf(protocol.TypeHello, protocol.Hello{
				Min:   protocol.ProtocolVersion,
				Max:   protocol.ProtocolVersion,
				Build: c.srv.build,
			})
			if err != nil || !c.sendCtrl(reply) {
				return
			}
			negotiated = true
			continue
		}

		switch f.Type {
		case protocol.TypeJSON:
			req, err := protocol.ReadJSON[protocol.Request](f)
			if err != nil {
				c.sendError("protocol_error", err.Error())
				return
			}
			c.srv.handleRequest(c, req)
		case protocol.TypeAck:
			ack, err := protocol.ReadAck(f)
			if err == nil {
				err = c.ack(ack)
			}
			if err != nil {
				c.sendError("protocol_error", err.Error())
				return
			}
		case protocol.TypeHello:
			c.sendError("protocol_error", "duplicate hello")
			return
		default:
			c.sendError("protocol_error", fmt.Sprintf("unexpected frame type %v", f.Type))
			return
		}
	}
}

func (c *client) writeLoop() {
	for {
		// Control frames take priority so DATA cannot starve events.
		select {
		case <-c.done:
			c.drainCtrl()
			c.conn.Close()
			return
		case f := <-c.ctrl:
			if err := protocol.WriteFrame(c.conn, f); err != nil {
				c.close()
			}
			continue
		default:
		}

		select {
		case <-c.done:
			c.drainCtrl()
			c.conn.Close()
			return
		case f := <-c.ctrl:
			if err := protocol.WriteFrame(c.conn, f); err != nil {
				c.close()
			}
		case f := <-c.data:
			if err := protocol.WriteFrame(c.conn, f); err != nil {
				c.close()
			}
		}
	}
}

// drainCtrl writes any queued control frames before the connection closes,
// so error messages are not lost.
func (c *client) drainCtrl() {
	for {
		select {
		case f := <-c.ctrl:
			if err := protocol.WriteFrame(c.conn, f); err != nil {
				return
			}
		default:
			return
		}
	}
}

// ack routes a client acknowledgment to its subscription. Acks for
// subscriptions that just ended are ignored.
func (c *client) ack(a protocol.Ack) error {
	c.mu.Lock()
	sub := c.subs[a.Sub.Stream]
	c.mu.Unlock()

	if sub == nil {
		return nil
	}
	if sub.id != a.Sub {
		return fmt.Errorf("daemon: ack for %v/%d does not match the subscription", a.Sub.Kind, a.Sub.Stream)
	}
	return sub.ack(a.Seq)
}

// sendCtrl queues a control frame. Overflow disconnects the client rather
// than silently losing state updates.
func (c *client) sendCtrl(f protocol.Frame) bool {
	select {
	case c.ctrl <- f:
		return true
	case <-c.done:
		return false
	default:
		c.close()
		return false
	}
}

// sendData queues a data frame, applying backpressure to its subscription.
func (c *client) sendData(f protocol.Frame) bool {
	select {
	case c.data <- f:
		return true
	case <-c.done:
		return false
	}
}

func (c *client) sendError(code, message string) {
	if f, err := frameOf(protocol.TypeError, protocol.Error{Code: code, Message: message}); err == nil {
		c.sendCtrl(f)
	}
}
