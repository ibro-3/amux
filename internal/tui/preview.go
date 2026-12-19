package tui

import (
	tea "charm.land/bubbletea/v2"

	"github.com/ibro-3/amux/internal/client"
	"github.com/ibro-3/amux/internal/emulator"
	"github.com/ibro-3/amux/internal/protocol"
)

// previewReadyMsg delivers a subscribed preview connection.
type previewReadyMsg struct {
	name string
	conn *client.Client
	err  error
}

// previewMsg carries raw PTY bytes for a preview.
type previewMsg struct {
	name string
	data []byte
}

// previewClosedMsg reports that a preview stream ended.
type previewClosedMsg struct{ name string }

// previewState is one live preview subscription rendered into a screen model.
type previewState struct {
	name   string
	conn   *client.Client
	screen *emulator.Screen
}

func newPreview(name string, conn *client.Client, cols, rows int) *previewState {
	p := &previewState{name: name, conn: conn, screen: emulator.New(cols, rows)}
	// DATA that arrived before the subscribe response must not be lost.
	for _, d := range conn.Pending {
		p.screen.Write(d.Bytes)
		_ = protocol.WriteAck(conn.Conn(), protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))})
	}
	conn.Pending = nil
	return p
}

func (p *previewState) feed(data []byte)      { p.screen.Write(data) }
func (p *previewState) resize(cols, rows int) { p.screen.Resize(cols, rows) }
func (p *previewState) render() string        { return p.screen.Text() }
func (p *previewState) close() {
	if p.conn != nil {
		p.conn.Close()
	}
}

// startPreview dials a dedicated connection and subscribes to the session.
func startPreview(stateDir, name string) tea.Cmd {
	return func() tea.Msg {
		conn, err := client.Dial(stateDir)
		if err != nil {
			return previewReadyMsg{name: name, err: err}
		}
		if err := conn.Request("session.subscribe", map[string]any{"name": name, "kind": "preview"}, nil); err != nil {
			conn.Close()
			return previewReadyMsg{name: name, err: err}
		}
		return previewReadyMsg{name: name, conn: conn}
	}
}

// readPreview waits for the next DATA frame; exactly one read is in flight per
// connection at a time.
func readPreview(p *previewState) tea.Cmd {
	conn, name := p.conn, p.name
	return func() tea.Msg {
		f, err := protocol.ReadFrame(conn.Conn())
		if err != nil {
			return previewClosedMsg{name: name}
		}
		if f.Type != protocol.TypeData {
			return previewMsg{name: name}
		}
		d, err := protocol.ReadData(f)
		if err != nil {
			return previewClosedMsg{name: name}
		}
		_ = protocol.WriteAck(conn.Conn(), protocol.Ack{Sub: d.Sub, Seq: d.Seq + uint64(len(d.Bytes))})
		return previewMsg{name: name, data: d.Bytes}
	}
}
