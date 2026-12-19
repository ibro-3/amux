// Package attach runs the byte-exact passthrough client for one session.
package attach

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/creack/pty"

	"github.com/ibro-3/amux/internal/client"
	"github.com/ibro-3/amux/internal/protocol"
)

// Options configure an attach.
type Options struct {
	// In is the input source, usually the terminal.
	In io.Reader
	// Out is the output sink, usually the terminal.
	Out io.Writer
	// TTY is the terminal whose modes are switched to raw mode.
	TTY *os.File
	// Prefix is the control byte that starts an amux binding (default Ctrl-a).
	Prefix byte
	// ReadOnly attaches as a viewer: no input, no resize.
	ReadOnly bool
}

type subscribeReply struct {
	Stream uint16 `json:"stream"`
	Kind   string `json:"kind"`
	From   uint64 `json:"from"`
	Key    string `json:"key"`
}

// requester serializes request frames written to the daemon connection.
type requester struct {
	mu   sync.Mutex
	conn interface{ Write([]byte) (int, error) } // net.Conn under the lock
	id   uint64
}

func (r *requester) request(method string, params any) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.id++
	req := protocol.Request{ID: r.id, Method: method}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return
		}
		req.Params = raw
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return
	}
	_ = protocol.WriteFrame(r.conn.(io.Writer), protocol.Frame{Type: protocol.TypeJSON, Payload: payload})
}

// Attach streams the session to the terminal until the user detaches with
// the prefix binding, or the connection ends.
func Attach(c *client.Client, name string, opts Options) error {
	if opts.TTY == nil {
		return errors.New("attach: a tty is required")
	}
	if opts.In == nil {
		opts.In = opts.TTY
	}
	if opts.Out == nil {
		opts.Out = opts.TTY
	}
	prefix := opts.Prefix
	if prefix == 0 {
		prefix = 0x01
	}

	wantKind := "attach"
	if opts.ReadOnly {
		wantKind = "viewer"
	}
	var sub subscribeReply
	if err := c.Request("session.subscribe", map[string]any{"name": name, "kind": wantKind}, &sub); err != nil {
		return fmt.Errorf("attach: subscribe: %w", err)
	}

	state, err := makeRaw(opts.TTY.Fd())
	if err != nil {
		return fmt.Errorf("attach: raw mode: %w", err)
	}
	defer func() { _ = restore(opts.TTY.Fd(), state) }()

	conn := c.Conn()
	req := &requester{conn: conn}
	done := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(done) }) }

	resize := func() {
		if opts.ReadOnly {
			return
		}
		ws, err := pty.GetsizeFull(opts.TTY)
		if err != nil || ws.Cols == 0 || ws.Rows == 0 {
			return
		}
		req.request("session.resize", map[string]any{"name": name, "cols": ws.Cols, "rows": ws.Rows})
	}

	// Replay what arrived while the subscribe response was in flight, then
	// switch to the live stream.
	for _, d := range c.Pending {
		if _, err := opts.Out.Write(d.Bytes); err != nil {
			return fmt.Errorf("attach: write replay: %w", err)
		}
		_ = protocol.WriteAck(conn, protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))})
	}
	c.Pending = nil

	resize()

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)
	go func() {
		for sig := range sigCh {
			if sig == syscall.SIGWINCH {
				resize()
				continue
			}
			stop()
			return
		}
	}()

	// Frame reader: live output and acks. Single reader of the connection.
	go func() {
		for {
			f, err := protocol.ReadFrame(conn)
			if err != nil {
				stop()
				return
			}
			if f.Type != protocol.TypeData {
				continue
			}
			d, err := protocol.ReadData(f)
			if err != nil {
				continue
			}
			if _, err := opts.Out.Write(d.Bytes); err != nil {
				stop()
				return
			}
			_ = protocol.WriteAck(conn, protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))})
		}
	}()

	// Input: prefix scanning then forwarding to the agent.
	if !opts.ReadOnly {
		go func() {
			scanner := newPrefixScanner(prefix)
			buf := make([]byte, 4096)
			for {
				n, err := opts.In.Read(buf)
				if n > 0 {
					for _, ev := range scanner.Feed(buf[:n]) {
						switch ev.action {
						case actionDetach:
							stop()
							return
						case actionForward:
							req.request("session.input", map[string]any{"name": name, "data": ev.data})
						}
					}
				}
				if err != nil {
					stop()
					return
				}
			}
		}()
	}

	<-done
	return nil
}
