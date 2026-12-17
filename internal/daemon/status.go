package daemon

import "sync"

// Status is a session's lifecycle state.
type Status string

// The fixed status vocabulary. Heuristics and adapters map onto these; they
// never introduce new states.
const (
	// StatusUnknown is the zero value and never reported.
	StatusUnknown  Status = ""
	StatusStarting Status = "starting"
	StatusWorking  Status = "working"
	StatusWaiting  Status = "waiting"
	StatusDone     Status = "done"
	StatusCrashed  Status = "crashed"
	StatusExited   Status = "exited"
)

// IsTerminal reports whether s is a final state.
func (s Status) IsTerminal() bool {
	return s == StatusDone || s == StatusCrashed || s == StatusExited
}

// canTransition is the single source of truth for legal status moves.
func canTransition(from, to Status) bool {
	if from.IsTerminal() || to == StatusUnknown || from == to {
		return false
	}
	switch from {
	case StatusUnknown:
		return to == StatusStarting
	case StatusStarting:
		return to == StatusWorking || to == StatusWaiting || to.IsTerminal()
	case StatusWorking:
		return to == StatusWaiting || to.IsTerminal()
	case StatusWaiting:
		return to == StatusWorking || to.IsTerminal()
	}
	return false
}

// StatusMachine owns a session status plus the hysteresis rules. Only
// heuristic working<->waiting flips are delayed; terminal states are always
// immediate and invalidate pending proposals.
type StatusMachine struct {
	mu      sync.Mutex
	cur     Status
	gen     uint64
	pending Status
}

// NewStatusMachine returns a machine in the starting state.
func NewStatusMachine() *StatusMachine {
	return &StatusMachine{cur: StatusStarting}
}

// Current returns the committed status.
func (m *StatusMachine) Current() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur
}

// Propose requests a non-terminal status change. It returns a generation and
// whether the change must wait for hysteresis: only working<->waiting flips
// do. When wait is false the status is already committed.
func (m *StatusMachine) Propose(to Status) (gen uint64, wait bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !canTransition(m.cur, to) {
		return 0, false
	}
	m.gen++
	if (m.cur == StatusWorking && to == StatusWaiting) || (m.cur == StatusWaiting && to == StatusWorking) {
		m.pending = to
		return m.gen, true
	}
	m.pending = StatusUnknown
	m.cur = to
	return m.gen, false
}

// Confirm commits a delayed proposal if gen is still the newest request. It
// returns the committed status and whether it committed.
func (m *StatusMachine) Confirm(gen uint64) (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if gen == 0 || gen != m.gen || m.pending == StatusUnknown {
		return m.cur, false
	}
	m.cur = m.pending
	m.pending = StatusUnknown
	m.gen++
	return m.cur, true
}

// Terminal commits a terminal status immediately and invalidates any pending
// proposal. It reports whether the status changed.
func (m *StatusMachine) Terminal(to Status) bool {
	if !to.IsTerminal() {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.gen++
	m.pending = StatusUnknown
	if m.cur == to || m.cur.IsTerminal() {
		return false
	}
	m.cur = to
	return true
}
