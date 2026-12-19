package tui

import (
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ibro-3/amux/internal/daemon"
)

// attentionRank orders sessions by how much they need the user.
func attentionRank(st daemon.Status) int {
	for i, s := range statusOrder {
		if s == st {
			return i
		}
	}
	return len(statusOrder)
}

// sortSessions returns a copy sorted by attention, then name.
func sortSessions(in []daemon.SessionInfo) []daemon.SessionInfo {
	out := append([]daemon.SessionInfo(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := attentionRank(out[i].Status), attentionRank(out[j].Status)
		if ri != rj {
			return ri < rj
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// filterSessions keeps sessions whose name or agent contains filter,
// case-insensitively.
func filterSessions(in []daemon.SessionInfo, filter string) []daemon.SessionInfo {
	if filter == "" {
		return in
	}
	f := strings.ToLower(filter)
	out := make([]daemon.SessionInfo, 0, len(in))
	for _, s := range in {
		if strings.Contains(strings.ToLower(s.Name), f) || strings.Contains(strings.ToLower(s.Agent), f) {
			out = append(out, s)
		}
	}
	return out
}

// badge is the status glyph. Symbols carry the meaning; color never does it
// alone.
func badge(st daemon.Status) string {
	switch st {
	case daemon.StatusWaiting:
		return "●"
	case daemon.StatusWorking:
		return "◐"
	case daemon.StatusStarting:
		return "…"
	case daemon.StatusDone:
		return "✓"
	case daemon.StatusCrashed:
		return "✗"
	case daemon.StatusExited:
		return "○"
	}
	return "?"
}

// sessionLine formats and styles one sidebar row. width is the full sidebar
// width, cursor column included.
func (m Model) sessionLine(s daemon.SessionInfo, selected bool, width int) string {
	cursor := "  "
	if selected {
		cursor = "▸ "
	}
	mark := " "
	if m.marked[s.Name] {
		mark = "*"
	}

	// Column budget: cursor(2) mark(1) space badge(1) space, then name and agent.
	const prefix = 6
	rest := max(width-prefix, 6)
	agentW := min(rest/3, 10)
	nameW := rest - agentW
	if agentW > 0 {
		nameW--
	}
	if agentW < 3 {
		agentW = 0
		nameW = rest
	}

	name := truncate(s.Name, nameW)
	agent := truncate(s.Agent, agentW)

	line := cursor
	if selected {
		line = m.st.selected.Render(cursor)
	}
	markText := mark
	if mark == "*" {
		markText = m.st.marked.Render(mark)
	}
	nameText := padRight(name, nameW)
	if selected {
		nameText = m.st.selected.Render(nameText)
	}
	line += markText + " " + m.st.statusStyle(s.Status).Render(badge(s.Status)) + " " + nameText
	if agent != "" {
		line += " " + m.st.dim.Render(agent)
	}
	return truncate(line, width)
}

// renderSidebar draws the session list, windowed so the cursor is always
// visible.
func (m Model) renderSidebar(width, rows int) string {
	visible := m.visible()
	start := 0
	if rows > 0 && len(visible) > rows {
		start = m.cursor - rows/2
		if start < 0 {
			start = 0
		}
		if start > len(visible)-rows {
			start = len(visible) - rows
		}
	}
	lines := make([]string, 0, rows)
	for i := start; i < len(visible) && len(lines) < rows; i++ {
		lines = append(lines, m.sessionLine(visible[i], i == m.cursor, width))
	}
	if len(visible) == 0 {
		if m.filter != "" {
			lines = append(lines, m.st.dim.Render(truncate("  no match for \""+m.filter+"\"", width)))
		} else {
			lines = append(lines, m.st.dim.Render("  no sessions"))
			lines = append(lines, m.st.dim.Render(truncate("  amux new <agent>", width)))
		}
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	return strings.Join(lines[:rows], "\n")
}

// previewTitle is the context line above the rendered preview.
func (m Model) previewTitle(width int) string {
	name := m.selectedName()
	if name == "" {
		return m.st.dim.Render(" no session selected")
	}
	var s daemon.SessionInfo
	for _, cand := range m.sessions {
		if cand.Name == name {
			s = cand
			break
		}
	}
	line := " " + m.st.title.Render(name) + "  " +
		m.st.statusStyle(s.Status).Render(badge(s.Status)+" "+string(s.Status))
	if s.Agent != "" {
		line += m.st.dim.Render("  " + s.Agent)
	}
	return truncate(line, width)
}

// renderPreview draws the selected session's screen under a context line.
func (m Model) renderPreview(width, rows int) string {
	out := make([]string, 0, rows)
	if rows > 0 {
		out = append(out, m.previewTitle(width))
	}
	if m.preview == nil {
		if m.selectedName() != "" {
			out = append(out, m.st.dim.Render(" waiting for preview…"))
		}
	} else {
		lines := strings.Split(m.preview.render(), "\n")
		for i := 0; i < rows-1 && i < len(lines); i++ {
			out = append(out, truncate(lines[i], width))
		}
	}
	for len(out) < rows {
		out = append(out, "")
	}
	return strings.Join(out[:rows], "\n")
}

// truncate cuts s to width display columns on grapheme boundaries, keeping
// ANSI sequences intact.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

// padRight pads s with spaces to width display columns.
func padRight(s string, width int) string {
	gap := width - lipgloss.Width(s)
	if gap <= 0 {
		return s
	}
	return s + strings.Repeat(" ", gap)
}
