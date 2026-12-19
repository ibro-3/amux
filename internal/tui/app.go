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
	"github.com/charmbracelet/x/ansi"

	"github.com/ibro-3/amux/internal/client"
	"github.com/ibro-3/amux/internal/daemon"
)

// The smallest terminal the layout supports; below this a message is shown
// instead of a broken interface.
const (
	minWidth  = 40
	minHeight = 10
)

// noticeTTL is how long a transient status message stays on screen.
const noticeTTL = 4 * time.Second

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
	modalConfirm
)

// Model is the TUI state.
type Model struct {
	ctrl     *client.Client
	stateDir string
	st       styles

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
	confirmTarget string
	notice        string
	noticeAt      time.Time
	err           error
	quitting      bool
}

// New returns the TUI model.
func New(opts Options) Model {
	return Model{
		ctrl:     opts.Client,
		stateDir: opts.StateDir,
		st:       newStyles(colorEnabled()),
		marked:   map[string]bool{},
	}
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
		if m.notice != "" && time.Since(m.noticeAt) > noticeTTL {
			m.notice = ""
		}
		return m, tea.Batch(refresh(m.ctrl), tick())
	case sessionsMsg:
		m.sessions = []daemon.SessionInfo(msg)
		m.err = nil
		m.pruneMarks()
		m.clampCursor()
		return m, m.ensurePreview()
	case errMsg:
		m.err = msg.err
		return m, nil
	case noticeMsg:
		m.notice = string(msg)
		m.noticeAt = time.Now()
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

	if m.modal == modalConfirm {
		switch msg.String() {
		case "y", "enter":
			target := m.confirmTarget
			m.modal = modalNone
			m.confirmTarget = ""
			if target != "" {
				return m, m.killSelected(target)
			}
		case "n", "esc":
			m.modal = modalNone
			m.confirmTarget = ""
		}
		return m, nil
	}

	if m.modal == modalFanout {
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
			m.modal = modalConfirm
			m.confirmTarget = name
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

// pruneMarks drops marks for sessions that no longer exist.
func (m *Model) pruneMarks() {
	if len(m.marked) == 0 {
		return
	}
	live := make(map[string]bool, len(m.sessions))
	for _, s := range m.sessions {
		live[s.Name] = true
	}
	for name := range m.marked {
		if !live[name] {
			delete(m.marked, name)
		}
	}
}

// View renders the interface.
func (m Model) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if m.width == 0 {
		return tea.NewView("loading…")
	}
	if m.width < minWidth || m.height < minHeight {
		return altScreen(m.renderTooSmall())
	}
	if m.help {
		return altScreen(m.renderHelp())
	}
	return altScreen(m.renderHeader() + "\n" + m.renderBody() + "\n" + m.renderFooter())
}

// altScreen keeps every full-screen view in the alternate screen, help and
// the too-small message included, so nothing leaks into scrollback.
func altScreen(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

// renderTooSmall explains the minimum size instead of drawing a broken
// layout.
func (m Model) renderTooSmall() string {
	lines := []string{
		"",
		"  " + m.st.title.Render("terminal too small"),
		"",
		fmt.Sprintf("  need at least %dx%d, have %dx%d", minWidth, minHeight, m.width, m.height),
		"",
		"  " + m.st.dim.Render("resize the terminal, or q to quit"),
	}
	for i := range lines {
		lines[i] = truncate(lines[i], m.width)
	}
	return strings.Join(lines, "\n")
}

// renderHeader is the top line: wordmark plus session counts by status, or
// the current error.
func (m Model) renderHeader() string {
	left := " " + m.st.wordmark.Render("amux")
	if m.err != nil {
		return truncate(left+"  "+m.st.err.Render("! "+m.err.Error()), m.width)
	}
	parts := []string{m.st.dim.Render(plural(len(m.sessions), "session"))}
	for _, st := range statusOrder {
		n := 0
		for _, s := range m.sessions {
			if s.Status == st {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, m.st.statusStyle(st).Render(fmt.Sprintf("%d %s", n, st)))
		}
	}
	return truncate(left+" "+m.st.sep.Render("·")+" "+strings.Join(parts, m.st.sep.Render(" · ")), m.width)
}

// plural formats a count with a naively pluralized noun.
func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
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

// previewRows is the row count of the rendered screen itself: the context
// line above it takes one row off the top.
func (m Model) previewRows() int { return max(m.bodyRows()-1, 1) }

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
		lines[i] = padRight(l, m.sidebarCols()) + m.st.sep.Render("│") + r
	}
	return strings.Join(lines, "\n")
}

// hint is one key/label pair in the footer.
type hint struct{ key, label string }

// hintsLine renders a hint set with keys emphasized.
func (m Model) hintsLine(hints []hint) string {
	parts := make([]string, len(hints))
	for i, h := range hints {
		parts[i] = m.st.key.Render(h.key) + " " + m.st.hint.Render(h.label)
	}
	return strings.Join(parts, "  ")
}

// defaultHints picks the richest hint set that fits the terminal.
func (m Model) defaultHints() string {
	full := []hint{
		{"j/k", "move"}, {"enter", "attach"}, {"/", "filter"}, {"space", "mark"},
		{"f", "fan-out"}, {"x", "close"}, {"?", "help"},
	}
	compact := []hint{{"j/k", "move"}, {"enter", "attach"}, {"x", "close"}, {"?", "help"}}
	minimal := []hint{{"?", "help"}}
	for _, set := range [][]hint{full, compact, minimal} {
		line := m.hintsLine(set)
		if ansi.StringWidth(line) <= m.width-2 {
			return " " + line
		}
	}
	return " " + m.hintsLine(minimal)
}

func (m Model) renderFooter() string {
	switch m.modal {
	case modalConfirm:
		line := " " + m.st.title.Render("close "+m.confirmTarget+"?") + "  " +
			m.hintsLine([]hint{{"y/enter", "close"}, {"n/esc", "cancel"}})
		return truncate(line, m.width)
	case modalFanout:
		line := " " + m.st.title.Render("fan-out to "+strings.Join(m.markedNames(), ", ")+":") +
			" " + m.modalText + m.st.title.Render("▏") + "  " + m.st.hint.Render("enter send  esc cancel")
		return truncate(line, m.width)
	}
	if m.filtering {
		line := " " + m.st.key.Render("/") + m.filter + m.st.title.Render("▏") +
			"  " + m.st.hint.Render("enter keep  esc clear")
		return truncate(line, m.width)
	}
	if m.notice != "" {
		return truncate(" "+m.st.notice.Render(m.notice), m.width)
	}
	if m.filter != "" {
		return truncate(" "+m.st.key.Render("/"+m.filter)+"  "+m.st.hint.Render("esc clear  ? help"), m.width)
	}
	return truncate(m.defaultHints(), m.width)
}

func (m Model) renderHelp() string {
	rows := [][2]string{
		{"j / k, up / down", "move through sessions"},
		{"enter", "attach to the selected session"},
		{"/", "filter by name or agent"},
		{"esc", "clear the filter"},
		{"space", "mark a session (for fan-out)"},
		{"f", "fan out one prompt to marked sessions"},
		{"x", "close the selected session"},
		{"q / ctrl+c", "quit"},
		{"?", "close this help"},
	}
	lines := []string{
		"",
		"  " + m.st.wordmark.Render("amux") + m.st.dim.Render("  agent-aware terminal multiplexer"),
		"",
		"  " + m.st.title.Render("keys"),
	}
	for _, r := range rows {
		lines = append(lines, "  "+m.st.key.Render(fmt.Sprintf("%-18s", r[0]))+m.st.hint.Render(r[1]))
	}
	legend := make([]string, 0, len(statusOrder))
	for _, st := range statusOrder {
		legend = append(legend, m.st.statusStyle(st).Render(badge(st)+" "+string(st)))
	}
	lines = append(lines,
		"",
		"  "+m.st.title.Render("status"),
		"  "+strings.Join(legend, m.st.dim.Render("  ")),
		"",
		"  "+m.st.dim.Render("press ? to go back"),
	)
	for i := range lines {
		lines[i] = truncate(lines[i], m.width)
	}
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	return strings.Join(lines, "\n")
}
