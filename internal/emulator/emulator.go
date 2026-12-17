// Package emulator models a terminal screen shared by the preview pane and
// waiting detection.
package emulator

import (
	"io"
	"strings"

	"charm.land/cvt"
)

// Screen is a terminal screen model: bytes in, rendered grid out.
type Screen struct {
	emu *cvt.Emulator
	w   int
	h   int
}

// New returns a screen of the given size.
func New(cols, rows int) *Screen {
	e := cvt.NewEmulator(cols, rows)
	// The emulator writes responses to terminal queries into a pipe;
	// without a reader, Write blocks once a query appears. Answering
	// queries is a daemon policy decision - the screen model discards
	// them.
	go io.Copy(io.Discard, e)
	return &Screen{emu: e, w: cols, h: rows}
}

// Write feeds PTY output into the screen.
func (s *Screen) Write(p []byte) { s.emu.Write(p) }

// Resize changes the screen size.
func (s *Screen) Resize(cols, rows int) {
	if cols == s.w && rows == s.h {
		return
	}
	s.emu.Resize(cols, rows)
	s.w, s.h = cols, rows
}

// Size returns the screen size.
func (s *Screen) Size() (cols, rows int) { return s.w, s.h }

// IsAltScreen reports whether the active buffer is the alternate screen.
func (s *Screen) IsAltScreen() bool { return s.emu.IsAltScreen() }

// Line returns one row as plain text, trailing spaces trimmed.
func (s *Screen) Line(y int) string {
	var b strings.Builder
	for x := 0; x < s.w; x++ {
		cell := s.emu.CellAt(x, y)
		if cell == nil || cell.Content == "" {
			b.WriteByte(' ')
			continue
		}
		b.WriteString(cell.Content)
		if cell.Width > 1 {
			x += cell.Width - 1
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// Text returns the whole grid as plain text.
func (s *Screen) Text() string {
	lines := make([]string, s.h)
	for y := 0; y < s.h; y++ {
		lines[y] = s.Line(y)
	}
	return strings.Join(lines, "\n")
}

// BottomLines returns the last n rows, top-down.
func (s *Screen) BottomLines(n int) []string {
	if n > s.h {
		n = s.h
	}
	out := make([]string, 0, n)
	for y := s.h - n; y < s.h; y++ {
		out = append(out, s.Line(y))
	}
	return out
}
