package tui

import (
	"os"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/ibro-3/amux/internal/daemon"
)

// styles is the TUI palette. Emphasis (bold, faint) is always applied so the
// interface stays readable in monochrome; color is added only when the
// terminal supports it. ANSI palette colors are used on purpose: they follow
// the user's theme instead of assuming a dark or light background.
type styles struct {
	enabled bool

	wordmark lipgloss.Style
	dim      lipgloss.Style
	sep      lipgloss.Style
	selected lipgloss.Style
	marked   lipgloss.Style
	notice   lipgloss.Style
	err      lipgloss.Style
	key      lipgloss.Style
	hint     lipgloss.Style
	title    lipgloss.Style

	status map[daemon.Status]lipgloss.Style
}

// statusOrder lists statuses by attention, highest first. It drives both the
// sidebar sort and the header summary.
var statusOrder = []daemon.Status{
	daemon.StatusWaiting,
	daemon.StatusCrashed,
	daemon.StatusWorking,
	daemon.StatusStarting,
	daemon.StatusDone,
	daemon.StatusExited,
}

// colorEnabled reports whether the terminal can show color. Only capability
// is checked, never the background color.
func colorEnabled() bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	return term.IsTerminal(os.Stdout.Fd())
}

// newStyles builds the palette. enabled controls color only.
func newStyles(enabled bool) styles {
	s := styles{
		enabled: enabled,
		status:  make(map[daemon.Status]lipgloss.Style, len(statusOrder)),
	}
	s.wordmark = lipgloss.NewStyle().Bold(true)
	s.dim = lipgloss.NewStyle().Faint(true)
	s.sep = lipgloss.NewStyle().Faint(true)
	s.selected = lipgloss.NewStyle().Bold(true)
	s.marked = lipgloss.NewStyle().Bold(true)
	s.notice = lipgloss.NewStyle()
	s.err = lipgloss.NewStyle().Bold(true)
	s.key = lipgloss.NewStyle().Bold(true)
	s.hint = lipgloss.NewStyle().Faint(true)
	s.title = lipgloss.NewStyle().Bold(true)

	for _, st := range statusOrder {
		s.status[st] = lipgloss.NewStyle()
	}
	if !enabled {
		return s
	}
	s.notice = s.notice.Foreground(lipgloss.Color("3"))
	s.err = s.err.Foreground(lipgloss.Color("1"))
	s.marked = s.marked.Foreground(lipgloss.Color("5"))
	s.status[daemon.StatusWaiting] = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true)
	s.status[daemon.StatusCrashed] = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	s.status[daemon.StatusWorking] = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	s.status[daemon.StatusStarting] = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Faint(true)
	s.status[daemon.StatusDone] = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	s.status[daemon.StatusExited] = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	return s
}

// statusStyle returns the style for a status, falling back to no styling.
func (s styles) statusStyle(st daemon.Status) lipgloss.Style {
	if stl, ok := s.status[st]; ok {
		return stl
	}
	return lipgloss.NewStyle()
}
