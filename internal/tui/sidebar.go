package tui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"

	"amux/internal/daemon"
)

// attentionRank orders sessions by how much they need the user.
func attentionRank(st daemon.Status) int {
	switch st {
	case daemon.StatusWaiting:
		return 0
	case daemon.StatusCrashed:
		return 1
	case daemon.StatusWorking:
		return 2
	case daemon.StatusStarting:
		return 3
	case daemon.StatusDone:
		return 4
	case daemon.StatusExited:
		return 5
	}
	return 6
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

// sessionLine formats one sidebar row.
func sessionLine(s daemon.SessionInfo, selected, marked bool, width int) string {
	cursor := "  "
	if selected {
		cursor = "▸ "
	}
	mark := " "
	if marked {
		mark = "*"
	}
	line := fmt.Sprintf("%s%s %s %-14s %s", cursor, mark, badge(s.Status), truncate(s.Name, 14), s.Agent)
	return truncate(line, width)
}

// renderSidebar draws the session list.
func (m Model) renderSidebar(width, rows int) string {
	visible := m.visible()
	lines := make([]string, 0, rows)
	for i, s := range visible {
		lines = append(lines, sessionLine(s, i == m.cursor, m.marked[s.Name], width))
	}
	if len(lines) == 0 {
		lines = append(lines, "  no sessions")
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	return strings.Join(lines[:rows], "\n")
}

// renderPreview draws the selected session's screen.
func (m Model) renderPreview(width, rows int) string {
	out := make([]string, rows)
	if m.preview == nil {
		out[0] = "  select a session"
		return strings.Join(out, "\n")
	}
	lines := strings.Split(m.preview.render(), "\n")
	for i := 0; i < rows; i++ {
		if i < len(lines) {
			out[i] = truncate(lines[i], width)
		}
	}
	return strings.Join(out, "\n")
}

// truncate cuts s to width display columns.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if used+rw > width-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}

// padRight pads s with spaces to width display columns.
func padRight(s string, width int) string {
	gap := width - lipgloss.Width(s)
	if gap <= 0 {
		return s
	}
	return s + strings.Repeat(" ", gap)
}
