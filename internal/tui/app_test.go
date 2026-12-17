package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"amux/internal/daemon"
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

	_, cmd := m.Update(key("x"))
	if cmd == nil {
		t.Fatal("x did not produce a kill command")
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
