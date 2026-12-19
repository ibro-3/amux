package daemon

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ibro-3/amux/internal/config"
)

func spawnTest(t *testing.T, command string, args ...string) *Session {
	t.Helper()
	s, err := Spawn(Options{
		Name:   "test",
		Agent:  config.Agent{Command: command, Args: args},
		Dir:    tempDir(t),
		LogDir: tempDir(t),
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	t.Cleanup(func() { _ = s.Kill() })
	return s
}

// waitForOutput consumes the ring until want appears, returning everything
// seen so far.
func waitForOutput(t *testing.T, s *Session, want string) string {
	t.Helper()

	var got strings.Builder
	var seq uint64
	timeout := time.After(5 * time.Second)

	for {
		start, end := s.Ring().Range()
		if seq < start {
			seq = start
		}
		if end > seq {
			if data, ok := s.Ring().Slice(seq, end); ok {
				got.Write(data)
				seq = end
			}
		}
		if strings.Contains(got.String(), want) {
			return got.String()
		}

		select {
		case <-s.OutputSignal():
		case <-timeout:
			t.Fatalf("timed out waiting for %q, got %q", want, got.String())
		}
	}
}

func TestSpawnReadWriteResize(t *testing.T) {
	s := spawnTest(t, "cat")

	if _, err := s.Write([]byte("hello\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	waitForOutput(t, s, "hello")

	if err := s.Resize(100, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if got := s.Log().Dropped(); got != 0 {
		t.Errorf("dropped = %d, want 0", got)
	}
}

func TestExitZero(t *testing.T) {
	s := spawnTest(t, "sh", "-c", "true")

	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for exit")
	}
	if got := s.Status(); got != StatusDone {
		t.Errorf("status = %q, want %q", got, StatusDone)
	}
	code, err := s.ExitCode()
	if err != nil || code != 0 {
		t.Errorf("ExitCode() = %d, %v; want 0, nil", code, err)
	}
}

func TestExitNonzero(t *testing.T) {
	s := spawnTest(t, "sh", "-c", "exit 3")

	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for exit")
	}
	if got := s.Status(); got != StatusCrashed {
		t.Errorf("status = %q, want %q", got, StatusCrashed)
	}
	code, _ := s.ExitCode()
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
}

func TestKillMarksExited(t *testing.T) {
	s := spawnTest(t, "sleep", "30")

	if err := s.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out after kill")
	}
	if got := s.Status(); got != StatusExited {
		t.Errorf("status = %q, want %q", got, StatusExited)
	}
}

func TestKillIdentityMismatch(t *testing.T) {
	s := spawnTest(t, "sleep", "30")

	s.mu.Lock()
	s.startMarker = "tampered"
	s.mu.Unlock()

	err := s.Kill()
	if !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("Kill() = %v, want ErrIdentityMismatch", err)
	}
	if err := syscall.Kill(s.PID(), 0); err != nil {
		t.Fatalf("process died despite identity mismatch: %v", err)
	}

	// The cleanup Kill also refuses; terminate the group manually.
	_ = syscall.Kill(-s.PID(), syscall.SIGKILL)
	<-s.Done()
}

func TestSetsid(t *testing.T) {
	if _, err := os.Stat("/proc"); err != nil {
		t.Skip("no /proc on this platform")
	}
	s := spawnTest(t, "sleep", "30")

	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", s.PID()))
	if err != nil {
		t.Fatalf("read stat: %v", err)
	}
	i := strings.LastIndexByte(string(stat), ')')
	fields := strings.Fields(string(stat)[i+1:])
	// fields[0] is field 3 (state); session id is field 6 -> index 3.
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		t.Fatalf("parse session id: %v", err)
	}
	if sid != s.PID() {
		t.Errorf("session id = %d, want %d (child must be a session leader)", sid, s.PID())
	}
}

func TestInputQueueFull(t *testing.T) {
	s, err := Spawn(Options{
		Name:       "q",
		Agent:      config.Agent{Command: "sleep", Args: []string{"30"}},
		Dir:        tempDir(t),
		LogDir:     tempDir(t),
		InputQueue: 4,
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	defer s.Kill()

	if _, err := s.Write([]byte("12345678")); !errors.Is(err, ErrInputFull) {
		t.Fatalf("Write() = %v, want ErrInputFull", err)
	}
}

func TestOrphans(t *testing.T) {
	if _, err := os.Stat("/proc"); err != nil {
		t.Skip("no /proc on this platform")
	}
	s := spawnTest(t, "sleep", "30")

	pids := Orphans("test")
	if !slices.Contains(pids, s.PID()) {
		t.Errorf("Orphans() = %v, want it to contain session pid %d", pids, s.PID())
	}
}

func TestStatusMachine(t *testing.T) {
	m := NewStatusMachine()
	if got := m.Current(); got != StatusStarting {
		t.Fatalf("initial status = %q, want %q", got, StatusStarting)
	}

	if _, wait := m.Propose(StatusWorking); wait {
		t.Error("starting->working must be immediate")
	}
	gen, wait := m.Propose(StatusWaiting)
	if !wait {
		t.Fatal("working->waiting must be delayed")
	}
	if _, ok := m.Confirm(gen + 1); ok {
		t.Error("a stale generation was confirmed")
	}

	// A newer proposal invalidates the older one.
	gen2, wait := m.Propose(StatusWaiting)
	if !wait {
		t.Fatal("a second working->waiting proposal must also be delayed")
	}
	if _, ok := m.Confirm(gen); ok {
		t.Error("an invalidated generation was confirmed")
	}
	if got, ok := m.Confirm(gen2); !ok || got != StatusWaiting {
		t.Errorf("Confirm(gen2) = %q, %v; want waiting, true", got, ok)
	}

	// Terminal states are never delayed and invalidate pending proposals.
	m2 := NewStatusMachine()
	m2.Propose(StatusWorking)
	gen, _ = m2.Propose(StatusWaiting)
	if !m2.Terminal(StatusDone) {
		t.Error("terminal transition was not committed")
	}
	if _, ok := m2.Confirm(gen); ok {
		t.Error("pending proposal survived a terminal transition")
	}
	if got := m2.Current(); got != StatusDone {
		t.Errorf("status = %q, want done", got)
	}
	if _, wait := m2.Propose(StatusWorking); wait || m2.Current() != StatusDone {
		t.Error("terminal status accepted a new proposal")
	}
}

func TestRingEvictsOnlyDurable(t *testing.T) {
	r := NewRing(4)
	r.Write([]byte("abcdef"))

	if start, end := r.Range(); start != 0 || end != 6 {
		t.Errorf("range = [%d,%d), want [0,6) before the log catches up", start, end)
	}

	r.SetDurable(4)
	if start, end := r.Range(); start != 2 || end != 6 {
		t.Errorf("range = [%d,%d), want [2,6)", start, end)
	}
	if _, ok := r.Slice(1, 6); ok {
		t.Error("Slice returned evicted bytes")
	}
	if data, ok := r.Slice(2, 6); !ok || string(data) != "cdef" {
		t.Errorf("Slice(2,6) = %q, %v; want cdef, true", data, ok)
	}

	r.SetDurable(6)
	r.Write([]byte("gh"))
	if start, _ := r.Range(); start != 4 {
		t.Errorf("start = %d, want 4 after capacity eviction", start)
	}
}

func TestWaitingDetection(t *testing.T) {
	s, err := Spawn(Options{
		Name:   "detect",
		Agent:  config.Agent{Command: "sh", Args: []string{"-c", `printf '\033[20;1HREADY> '; sleep 2`}, PromptPattern: `READY> `},
		Dir:    tempDir(t),
		LogDir: tempDir(t),
	})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	t.Cleanup(func() { _ = s.Kill() })

	deadline := time.After(5 * time.Second)
	for {
		if got := s.Status(); got == StatusWaiting {
			return
		}
		select {
		case <-s.StatusSignal():
		case <-deadline:
			t.Fatalf("status = %q, want waiting", s.Status())
		}
	}
}
