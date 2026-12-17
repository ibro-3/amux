// Package tui implements the bubbletea terminal user interface.
package tui

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"amux/internal/client"
	"amux/internal/daemon"
)

// Options configure the TUI.
type Options struct {
	// Client is the control connection to the daemon.
	Client *client.Client
	// StateDir is where the daemon socket record lives.
	StateDir string
}

// tickMsg refreshes the session list.
type tickMsg time.Time

// sessionsMsg carries a fresh session list.
type sessionsMsg []daemon.SessionInfo

// errMsg carries an operation error.
type errMsg struct{ err error }

// noticeMsg shows a transient status line.
type noticeMsg string

// modalKind is the open overlay, if any.
type modalKind int

const (
	modalNone modalKind = iota
	modalFanout
)

// Model is the TUI state.
type Model struct {
	ctrl     *client.Client
	stateDir string

	sessions  []daemon.SessionInfo
	cursor    int
	filter    string
	filtering bool
	marked    map[string]bool

	width, height int
	preview       *previewState
	help          bool
	modal         modalKind
	modalText     string
	notice        string
	err           error
	quitting      bool
}

// New returns the TUI model.
func New(opts Options) Model {
	return Model{ctrl: opts.Client, stateDir: opts.StateDir, marked: map[string]bool{}}
}

// Init starts the first refresh.
func (m Model) Init() tea.Cmd {
	return tea.Batch(refresh(m.ctrl), tick())
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func refresh(c *client.Client) tea.Cmd {
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		var list []daemon.SessionInfo
		if err := c.Request("session.list", nil, &list); err != nil {
			return errMsg{err}
		}
		return sessionsMsg(list)
	}
}

// Update handles one message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.preview != nil {
			m.preview.resize(m.previewCols(), m.previewRows())
		}
		return m, nil
	case tickMsg:
		return m, tea.Batch(refresh(m.ctrl), tick())
	case sessionsMsg:
		m.sessions = []daemon.SessionInfo(msg)
		m.clampCursor()
		return m, m.ensurePreview()
	case errMsg:
		m.err = msg.err
		return m, nil
	case noticeMsg:
		m.notice = string(msg)
		return m, nil
	case previewReadyMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		if msg.name != m.selectedName() {
			msg.conn.Close()
			return m, nil
		}
		if m.preview != nil {
			m.preview.close()
		}
		m.preview = newPreview(msg.name, msg.conn, m.previewCols(), m.previewRows())
		return m, readPreview(m.preview)
	case previewMsg:
		if m.preview != nil && msg.name == m.preview.name {
			if msg.data != nil {
				m.preview.feed(msg.data)
			}
			return m, readPreview(m.preview)
		}
		return m, nil
	case previewClosedMsg:
		if m.preview != nil && msg.name == m.preview.name {
			m.preview.close()
			m.preview = nil
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// ensurePreview keeps the preview stream pointed at the selected session.
func (m *Model) ensurePreview() tea.Cmd {
	name := m.selectedName()
	if m.preview != nil && (name == "" || m.preview.name != name) {
		m.preview.close()
		m.preview = nil
	}
	if name == "" || m.stateDir == "" || m.preview != nil {
		return nil
	}
	return startPreview(m.stateDir, name)
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.Key()

	if m.modal != modalNone {
		switch key.Code {
		case tea.KeyEsc:
			m.modal = modalNone
			m.modalText = ""
		case tea.KeyEnter:
			text := m.modalText
			m.modal = modalNone
			m.modalText = ""
			if text != "" {
				return m, m.sendFanout(text)
			}
		case tea.KeyBackspace:
			if len(m.modalText) > 0 {
				r := []rune(m.modalText)
				m.modalText = string(r[:len(r)-1])
			}
		default:
			if key.Text != "" {
				m.modalText += key.Text
			}
		}
		return m, nil
	}

	if m.filtering {
		switch key.Code {
		case tea.KeyEsc:
			m.filtering = false
			m.filter = ""
		case tea.KeyEnter:
			m.filtering = false
		case tea.KeyBackspace:
			if len(m.filter) > 0 {
				r := []rune(m.filter)
				m.filter = string(r[:len(r)-1])
			}
		default:
			if key.Text != "" {
				m.filter += key.Text
			}
		}
		m.clampCursor()
		return m, m.ensurePreview()
	}

	switch msg.String() {
	case "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "up", "k":
		m.moveCursor(-1)
		return m, m.ensurePreview()
	case "down", "j":
		m.moveCursor(1)
		return m, m.ensurePreview()
	case "/":
		m.filtering = true
	case "esc":
		m.filter = ""
		m.clampCursor()
		return m, m.ensurePreview()
	case "?":
		m.help = !m.help
	case " ", "space":
		if name := m.selectedName(); name != "" {
			m.marked[name] = !m.marked[name]
		}
	case "enter":
		if name := m.selectedName(); name != "" {
			return m, attachCmd(name)
		}
	case "x":
		if name := m.selectedName(); name != "" {
			return m, m.killSelected(name)
		}
	case "f":
		if len(m.markedNames()) > 0 {
			m.modal = modalFanout
		} else {
			m.notice = "mark sessions with space before fanning out"
		}
	}
	return m, nil
}

// markedNames returns the marked sessions, sorted.
func (m Model) markedNames() []string {
	names := make([]string, 0, len(m.marked))
	for name, on := range m.marked {
		if on {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// attachCmd suspends the TUI and attaches to the session in a child amux.
func attachCmd(name string) tea.Cmd {
	self, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return errMsg{err} }
	}
	cmd := exec.Command(self, "attach", name)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return errMsg{err}
		}
		return noticeMsg("detached from " + name)
	})
}

// killSelected closes a session via the daemon.
func (m Model) killSelected(name string) tea.Cmd {
	c := m.ctrl
	return func() tea.Msg {
		if err := c.Request("session.kill", map[string]any{"name": name}, nil); err != nil {
			return errMsg{err}
		}
		return noticeMsg("closed " + name)
	}
}

// sendFanout sends one prompt to every marked session, interpolating
// {{session}}, {{agent}} and {{worktree}} per target.
func (m Model) sendFanout(text string) tea.Cmd {
	c := m.ctrl
	targets := m.markedNames()
	if len(targets) == 0 {
		if name := m.selectedName(); name != "" {
			targets = []string{name}
		}
	}
	byName := make(map[string]daemon.SessionInfo, len(m.sessions))
	for _, s := range m.sessions {
		byName[s.Name] = s
	}
	return func() tea.Msg {
		var failed []string
		for _, name := range targets {
			info := byName[name]
			msg := strings.NewReplacer(
				"{{session}}", name,
				"{{agent}}", info.Agent,
				"{{worktree}}", info.Worktree,
			).Replace(text)
			if err := c.Request("session.input", map[string]any{"name": name, "data": []byte(msg + "\r")}, nil); err != nil {
				failed = append(failed, name)
			}
		}
		if len(failed) > 0 {
			return noticeMsg(fmt.Sprintf("fan-out: %d sent, failed: %s", len(targets)-len(failed), strings.Join(failed, ", ")))
		}
		return noticeMsg(fmt.Sprintf("fan-out: sent to %d sessions", len(targets)))
	}
}

func (m Model) visible() []daemon.SessionInfo {
	return filterSessions(sortSessions(m.sessions), m.filter)
}

func (m Model) selectedName() string {
	visible := m.visible()
	if m.cursor < 0 || m.cursor >= len(visible) {
		return ""
	}
	return visible[m.cursor].Name
}

func (m *Model) clampCursor() {
	n := len(m.visible())
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) moveCursor(delta int) {
	m.cursor += delta
	m.clampCursor()
}

// View renders the interface.
func (m Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if m.width == 0 {
		return tea.NewView("loading…")
	}
	if m.help {
		return tea.NewView(m.renderHelp())
	}

	header := " amux"
	if m.err != nil {
		header += "   ! " + m.err.Error()
	}
	v := tea.NewView(header + "\n" + m.renderBody() + "\n" + m.renderFooter())
	v.AltScreen = true
	return v
}

func (m Model) bodyRows() int {
	if m.height < 4 {
		return 1
	}
	return m.height - 2
}

func (m Model) sidebarCols() int {
	w := m.width / 3
	if w < 24 {
		w = 24
	}
	if w > 34 {
		w = 34
	}
	if w > m.width/2 {
		w = m.width / 2
	}
	return w
}

func (m Model) previewCols() int { return max(m.width-m.sidebarCols()-1, 1) }

func (m Model) previewRows() int { return m.bodyRows() }

func (m Model) renderBody() string {
	rows := m.bodyRows()
	side := strings.Split(m.renderSidebar(m.sidebarCols(), rows), "\n")
	prev := strings.Split(m.renderPreview(m.previewCols(), rows), "\n")

	lines := make([]string, rows)
	for i := 0; i < rows; i++ {
		var l, r string
		if i < len(side) {
			l = side[i]
		}
		if i < len(prev) {
			r = prev[i]
		}
		lines[i] = padRight(l, m.sidebarCols()) + "│" + r
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderFooter() string {
	if m.modal == modalFanout {
		return fmt.Sprintf(" fan-out to %s: %s▏  enter: send  esc: cancel", strings.Join(m.markedNames(), ", "), m.modalText)
	}
	if m.filtering {
		return fmt.Sprintf(" /%s▏  enter: keep  esc: clear", m.filter)
	}
	hint := " j/k: move  enter: attach  /: filter  space: mark  f: fan-out  x: close  q: quit  ?: help"
	if m.notice != "" {
		hint = " " + m.notice + "   " + hint
	}
	if m.filter != "" {
		hint = fmt.Sprintf(" filter: %s  %s", m.filter, hint)
	}
	return hint
}

func (m Model) renderHelp() string {
	return strings.Join([]string{
		"",
		"  amux - agent-aware terminal multiplexer",
		"",
		"  j / k, up / down   move through sessions",
		"  enter              attach to the selected session",
		"  /                  filter by name or agent",
		"  esc                clear the filter",
		"  space              mark a session (for fan-out)",
		"  f                  fan out one prompt to marked sessions",
		"  x                  close the selected session",
		"  q / ctrl+c         quit",
		"  ?                  close this help",
		"",
		"  press ? to go back",
	}, "\n")
}
