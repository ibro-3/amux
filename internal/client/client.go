// Package client implements the amux CLI's connection to the daemon.
package client

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ibro-3/amux/internal/daemon"
	"github.com/ibro-3/amux/internal/protocol"
)

// Client is one CLI connection to the daemon.
type Client struct {
	conn   net.Conn
	nextID uint64
	// Events collects broadcasts seen while waiting for responses.
	Events []protocol.Event
	// Pending collects DATA frames that arrived before the response they
	// belong with (a subscription can start streaming immediately).
	Pending []protocol.Data

	mu sync.Mutex
}

// Dial connects to the daemon socket recorded in stateDir (or the default
// socket path) and performs the HELLO handshake.
func Dial(stateDir string) (*Client, error) {
	path, err := socketPath(stateDir)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("client: connect %s: %w", path, err)
	}

	c := &Client{conn: conn}
	if err := protocol.WriteHello(conn, protocol.Hello{
		Min:   protocol.ProtocolVersion,
		Max:   protocol.ProtocolVersion,
		Build: "cli",
	}); err != nil {
		conn.Close()
		return nil, fmt.Errorf("client: hello: %w", err)
	}
	f, err := protocol.ReadFrame(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("client: read hello: %w", err)
	}
	if _, err := protocol.ReadHello(f); err != nil {
		conn.Close()
		return nil, fmt.Errorf("client: hello reply: %w", err)
	}
	return c, nil
}

// socketPath prefers the path the running daemon recorded.
func socketPath(stateDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(stateDir, "socket.path"))
	if err == nil {
		return string(data), nil
	}
	if !os.IsNotExist(err) {
		return "", fmt.Errorf("client: read socket path: %w", err)
	}
	return daemon.DefaultSocketPath()
}

// Request sends a method call and decodes its result. Interleaved events are
// collected in Events. Requests are serialized: one connection has one reader.
func (c *Client) Request(method string, params, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.nextID++
	req := protocol.Request{ID: c.nextID, Method: method}
	if params != nil {
		raw, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("client: marshal params: %w", err)
		}
		req.Params = raw
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("client: marshal request: %w", err)
	}
	if err := protocol.WriteFrame(c.conn, protocol.Frame{Type: protocol.TypeJSON, Payload: payload}); err != nil {
		return fmt.Errorf("client: write request: %w", err)
	}

	for {
		f, err := protocol.ReadFrame(c.conn)
		if err != nil {
			return fmt.Errorf("client: read response: %w", err)
		}
		switch f.Type {
		case protocol.TypeEvent:
			ev, err := protocol.ReadJSON[protocol.Event](f)
			if err == nil {
				c.Events = append(c.Events, ev)
			}
		case protocol.TypeJSON:
			resp, err := protocol.ReadJSON[protocol.Response](f)
			if err != nil {
				return fmt.Errorf("client: decode response: %w", err)
			}
			if resp.ID != req.ID {
				continue
			}
			if resp.Error != nil {
				return resp.Error
			}
			if result != nil && len(resp.Result) > 0 {
				if err := json.Unmarshal(resp.Result, result); err != nil {
					return fmt.Errorf("client: decode result: %w", err)
				}
			}
			return nil
		case protocol.TypeError:
			perr, _ := protocol.ReadJSON[protocol.Error](f)
			return &perr
		case protocol.TypeData:
			// Buffer data for a subscription that started streaming
			// before its response was read.
			if d, err := protocol.ReadData(f); err == nil {
				c.Pending = append(c.Pending, d)
			}
		default:
			return fmt.Errorf("client: unexpected frame %v", f.Type)
		}
	}
}

// Conn exposes the connection for the attach command.
func (c *Client) Conn() net.Conn { return c.conn }

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }
