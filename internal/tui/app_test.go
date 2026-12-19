package tui

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/ibro-3/amux/internal/daemon"
)

func key(s string) tea.KeyPressMsg {
	switch s {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEsc}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	default:
		return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
	}
}

func names(list []daemon.SessionInfo) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.Name
	}
	return out
}

func TestAttentionSort(t *testing.T) {
	in := []daemon.SessionInfo{
		{Name: "done-1", Status: daemon.StatusDone},
		{Name: "work-1", Status: daemon.StatusWorking},
		{Name: "wait-1", Status: daemon.StatusWaiting},
		{Name: "crash-1", Status: daemon.StatusCrashed},
	}
	got := names(sortSessions(in))
	want := []string{"wait-1", "crash-1", "work-1", "done-1"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if in[0].Name != "done-1" {
		t.Error("sortSessions mutated its input")
	}
}

func TestFilter(t *testing.T) {
	in := []daemon.SessionInfo{
		{Name: "claude-1", Agent: "claude"},
		{Name: "codex-2", Agent: "codex"},
	}
	if got := filterSessions(in, "CODEX"); len(got) != 1 || got[0].Name != "codex-2" {
		t.Errorf("filter CODEX = %v", names(got))
	}
	if got := filterSessions(in, "zzz"); len(got) != 0 {
		t.Errorf("filter zzz = %v", names(got))
	}
	if got := filterSessions(in, ""); len(got) != 2 {
		t.Errorf("empty filter = %v", names(got))
	}
}

func TestCursorClamps(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a"}, {Name: "b"}}

	m.moveCursor(5)
	if m.cursor != 1 {
		t.Fatalf("cursor = %d, want 1", m.cursor)
	}
	m.moveCursor(-5)
	if m.cursor != 0 {
		t.Fatalf("cursor = %d, want 0", m.cursor)
	}
}

func TestKeyNavigation(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{
		{Name: "a", Status: daemon.StatusWaiting},
		{Name: "b", Status: daemon.StatusWorking},
	}

	updated, _ := m.Update(key("j"))
	m = updated.(Model)
	if m.cursor != 1 {
		t.Fatalf("cursor = %d, want 1 after j", m.cursor)
	}
	updated, _ = m.Update(key("k"))
	m = updated.(Model)
	if m.cursor != 0 {
		t.Fatalf("cursor = %d, want 0 after k", m.cursor)
	}
}

func TestFilterKeys(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "alpha"}, {Name: "beta"}}

	updated, _ := m.Update(key("/"))
	m = updated.(Model)
	if !m.filtering {
		t.Fatal("not in filter mode after /")
	}
	for _, r := range "al" {
		updated, _ = m.Update(key(string(r)))
		m = updated.(Model)
	}
	if m.filter != "al" {
		t.Fatalf("filter = %q, want al", m.filter)
	}
	updated, _ = m.Update(key("backspace"))
	m = updated.(Model)
	if m.filter != "a" {
		t.Fatalf("filter = %q, want a", m.filter)
	}
	updated, _ = m.Update(key("esc"))
	m = updated.(Model)
	if m.filtering || m.filter != "" {
		t.Fatalf("filter not cleared: filtering=%v filter=%q", m.filtering, m.filter)
	}
}

func TestMark(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a"}}

	updated, _ := m.Update(key(" "))
	m = updated.(Model)
	if !m.marked["a"] {
		t.Fatal("space did not mark the session")
	}
	updated, _ = m.Update(key(" "))
	m = updated.(Model)
	if m.marked["a"] {
		t.Fatal("second space did not unmark")
	}
}

func TestViewShowsSessions(t *testing.T) {
	m := New(Options{})
	m.width, m.height = 80, 24
	m.sessions = []daemon.SessionInfo{{Name: "claude-1", Agent: "claude", Status: daemon.StatusWaiting}}

	out := m.View()
	if !strings.Contains(out.Content, "claude-1") {
		t.Errorf("view does not show the session: %q", out.Content)
	}
	if !strings.Contains(out.Content, "●") {
		t.Errorf("view does not show the waiting badge: %q", out.Content)
	}
}

func TestQuit(t *testing.T) {
	m := New(Options{})

	updated, cmd := m.Update(key("q"))
	m = updated.(Model)
	if !m.quitting || cmd == nil {
		t.Fatal("q did not quit")
	}
}

func TestEnterAttaches(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}

	_, cmd := m.Update(key("enter"))
	if cmd == nil {
		t.Fatal("enter did not produce an attach command")
	}
}

func TestKillKey(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}

	updated, cmd := m.Update(key("x"))
	m = updated.(Model)
	if cmd != nil {
		t.Fatal("x killed the session without confirmation")
	}
	if m.modal != modalConfirm || m.confirmTarget != "a" {
		t.Fatalf("x did not open the confirm modal: modal=%v target=%q", m.modal, m.confirmTarget)
	}

	_, cmd = m.Update(key("y"))
	if cmd == nil {
		t.Fatal("y did not produce a kill command")
	}
}

func TestKillConfirmCancel(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}

	updated, _ := m.Update(key("x"))
	m = updated.(Model)
	updated, cmd := m.Update(key("esc"))
	m = updated.(Model)
	if cmd != nil {
		t.Fatal("esc still produced a kill command")
	}
	if m.modal != modalNone {
		t.Fatal("esc did not close the confirm modal")
	}
}

func TestFanoutModal(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}

	updated, _ := m.Update(key(" "))
	m = updated.(Model)
	updated, _ = m.Update(key("f"))
	m = updated.(Model)
	if m.modal != modalFanout {
		t.Fatal("f did not open the fan-out modal")
	}

	for _, r := range "hi" {
		updated, _ = m.Update(key(string(r)))
		m = updated.(Model)
	}
	if m.modalText != "hi" {
		t.Fatalf("modal text = %q, want hi", m.modalText)
	}

	updated, cmd := m.Update(key("enter"))
	m = updated.(Model)
	if m.modal != modalNone || m.modalText != "" {
		t.Fatalf("modal not closed: %v %q", m.modal, m.modalText)
	}
	if cmd == nil {
		t.Fatal("enter did not produce a send command")
	}
}

func TestFanoutModalEsc(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}
	m.marked["a"] = true

	updated, _ := m.Update(key("f"))
	m = updated.(Model)
	updated, _ = m.Update(key("esc"))
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatal("esc did not close the modal")
	}
}

func TestFanoutRequiresMarks(t *testing.T) {
	m := New(Options{})
	m.sessions = []daemon.SessionInfo{{Name: "a", Status: daemon.StatusWaiting}}

	updated, _ := m.Update(key("f"))
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatal("fan-out opened without marked sessions")
	}
	if m.notice == "" {
		t.Fatal("no notice explaining why fan-out did not open")
	}
}

func TestFooterAndHeaderFitWidth(t *testing.T) {
	for _, w := range []int{20, 30, 40, 60, 80, 120} {
		m := New(Options{})
		m.width, m.height = w, 24
		m.sessions = []daemon.SessionInfo{
			{Name: "claude-1", Agent: "claude", Status: daemon.StatusWaiting},
			{Name: "codex-2", Agent: "codex", Status: daemon.StatusWorking},
		}
		for name, line := range map[string]string{
			"header": m.renderHeader(),
			"footer": m.renderFooter(),
		} {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("%s at width %d is %d columns: %q", name, w, got, line)
			}
		}
	}
}

func TestViewFitsTerminal(t *testing.T) {
	m := New(Options{})
	m.width, m.height = 80, 24
	m.sessions = []daemon.SessionInfo{
		{Name: "claude-1", Agent: "claude", Status: daemon.StatusWaiting},
		{Name: "codex-2", Agent: "codex", Status: daemon.StatusWorking},
	}
	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("view has %d lines, want 24", len(lines))
	}
	for i, line := range lines {
		if got := lipgloss.Width(line); got > 80 {
			t.Errorf("line %d is %d columns: %q", i, got, line)
		}
	}
}

func TestTooSmall(t *testing.T) {
	m := New(Options{})
	m.width, m.height = 20, 5
	v := m.View()
	if !strings.Contains(v.Content, "too small") {
		t.Fatalf("no too-small message: %q", v.Content)
	}
	if !v.AltScreen {
		t.Error("too-small view left the alt screen")
	}
}

func TestHelpStaysAltScreen(t *testing.T) {
	m := New(Options{})
	m.width, m.height = 80, 24
	m.help = true
	v := m.View()
	if !v.AltScreen {
		t.Error("help view left the alt screen")
	}
	if !strings.Contains(v.Content, "keys") || !strings.Contains(v.Content, "waiting") {
		t.Errorf("help lacks the key list or the status legend: %q", v.Content)
	}
}

func TestMarksPruned(t *testing.T) {
	m := New(Options{})
	m.marked["gone"] = true
	m.marked["live"] = true
	updated, _ := m.Update(sessionsMsg{{Name: "live"}})
	m = updated.(Model)
	if m.marked["gone"] {
		t.Error("mark for a vanished session survived")
	}
	if !m.marked["live"] {
		t.Error("mark for a live session was dropped")
	}
}

func TestErrClearsOnRefresh(t *testing.T) {
	m := New(Options{})
	m.err = errors.New("daemon gone")
	updated, _ := m.Update(sessionsMsg{})
	m = updated.(Model)
	if m.err != nil {
		t.Errorf("error survived a successful refresh: %v", m.err)
	}
}

func TestNoticeExpires(t *testing.T) {
	m := New(Options{})
	m.notice = "sent"
	m.noticeAt = time.Now().Add(-noticeTTL - time.Second)
	updated, _ := m.Update(tickMsg(time.Now()))
	m = updated.(Model)
	if m.notice != "" {
		t.Errorf("stale notice survived: %q", m.notice)
	}
}

func TestSidebarWindowKeepsCursorVisible(t *testing.T) {
	m := New(Options{})
	for i := 0; i < 30; i++ {
		m.sessions = append(m.sessions, daemon.SessionInfo{Name: fmt.Sprintf("s-%02d", i)})
	}
	m.cursor = 25
	side := strings.Split(m.renderSidebar(24, 10), "\n")
	if len(side) != 10 {
		t.Fatalf("sidebar has %d rows, want 10", len(side))
	}
	if joined := strings.Join(side, "\n"); !strings.Contains(joined, "s-25") {
		t.Errorf("cursor row not visible:\n%s", joined)
	}
}

func TestPreviewTitleShowsContext(t *testing.T) {
	m := New(Options{})
	m.width, m.height = 80, 24
	m.sessions = []daemon.SessionInfo{{Name: "alpha", Agent: "claude", Status: daemon.StatusWaiting}}
	out := m.renderPreview(40, 5)
	if !strings.Contains(out, "alpha") || !strings.Contains(out, "waiting") || !strings.Contains(out, "claude") {
		t.Errorf("preview title lacks context: %q", out)
	}
}

// update rewrites golden files: go test ./internal/tui -update
var update = flag.Bool("update", false, "rewrite golden files")

func TestGoldenFrame(t *testing.T) {
	m := New(Options{})
	m.st = newStyles(false) // snapshot is color-independent
	m.width, m.height = 80, 24
	m.sessions = []daemon.SessionInfo{
		{Name: "claude-1", Agent: "claude", Status: daemon.StatusWaiting},
		{Name: "codex-2", Agent: "codex", Status: daemon.StatusWorking},
		{Name: "gemini-3", Agent: "gemini", Status: daemon.StatusCrashed},
		{Name: "opencode-4", Agent: "opencode", Status: daemon.StatusDone},
	}
	m.marked["codex-2"] = true
	m.cursor = 1

	got := ansi.Strip(m.View().Content)
	golden := filepath.Join("testdata", "frame_80x24.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("frame changed; rerun with -update after confirming the new layout:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestColoredViewFitsWidth(t *testing.T) {
	m := New(Options{})
	m.st = newStyles(true)
	m.width, m.height = 80, 24
	m.sessions = []daemon.SessionInfo{
		{Name: "claude-1", Agent: "claude", Status: daemon.StatusWaiting},
		{Name: "codex-2", Agent: "codex", Status: daemon.StatusCrashed},
	}
	content := m.View().Content
	if !strings.Contains(content, "\x1b[") {
		t.Fatal("colored view contains no ANSI sequences")
	}
	for i, line := range strings.Split(content, "\n") {
		if got := lipgloss.Width(line); got > 80 {
			t.Errorf("line %d is %d columns with color on: %q", i, got, line)
		}
	}
}
