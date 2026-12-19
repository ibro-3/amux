package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/ibro-3/amux/internal/agent"
	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/emulator"
	"github.com/ibro-3/amux/internal/logging"
)

// Errors reported by session operations.
var (
	// ErrIdentityMismatch means the recorded process is gone or the pid now
	// belongs to something else; nothing was signalled.
	ErrIdentityMismatch = errors.New("daemon: process identity mismatch")
	// ErrUnkillable means the process did not exit after SIGKILL.
	ErrUnkillable = errors.New("daemon: process did not exit")
	// ErrSessionClosed means the session has already ended.
	ErrSessionClosed = errors.New("daemon: session closed")
	// ErrInputFull means the input queue is full; the client should retry.
	ErrInputFull = errors.New("daemon: input queue full")
)

// Options configure a session spawn.
type Options struct {
	// Name identifies the session; it is also the log directory name.
	Name string
	// AgentName is the configured agent name (e.g. "claude").
	AgentName string
	// Agent is the resolved agent definition to run.
	Agent config.Agent
	// Dir is the working directory for the agent.
	Dir string
	// Worktree is the session worktree path, when one exists.
	Worktree string
	// LogDir is the parent directory for session logs.
	LogDir string
	// SocketPath, when set, is exported to the agent as AMUX_SOCKET.
	SocketPath string
	// Rows and Cols size the initial PTY (default 24x80).
	Rows, Cols uint16
	// RingSize bounds the in-memory replay ring (default 4 MiB).
	RingSize int
	// InputQueue bounds queued input bytes (default 1 MiB).
	InputQueue int
	// KillGrace is the SIGTERM to SIGKILL delay (default 5s).
	KillGrace time.Duration
	// ReapTimeout bounds the wait after SIGKILL (default 10s).
	ReapTimeout time.Duration
}

// Session is one agent process running in a PTY, with its log, replay ring
// and status machine.
type Session struct {
	name       string
	agentName  string
	worktree   string
	agent      config.Agent
	log        *logging.Session
	ring       *Ring
	status     *StatusMachine
	ptmx       *os.File
	cmd        *exec.Cmd
	grace      time.Duration
	reap       time.Duration
	inputLimit int

	screenMu       sync.Mutex
	screen         *emulator.Screen
	detector       *agent.Detector
	lastHeuristic  time.Time
	writerAttached atomic.Bool

	input     chan []byte
	outputSig chan struct{}
	statusSig chan struct{}
	done      chan struct{}

	mu           sync.Mutex
	pid          int
	pgid         int
	startMarker  string
	killed       bool
	inputPending int
	exitCode     int
	waitErr      error
}

// Spawn starts an agent in a PTY. creack/pty puts the child in its own
// session (setsid), so its process group is exactly its own pid and amux can
// never signal itself through it.
func Spawn(opts Options) (*Session, error) {
	if opts.Agent.Command == "" {
		return nil, errors.New("daemon: agent command is required")
	}
	if opts.Name == "" {
		return nil, errors.New("daemon: session name is required")
	}
	if opts.Dir == "" {
		return nil, errors.New("daemon: working directory is required")
	}
	if opts.LogDir == "" {
		return nil, errors.New("daemon: log directory is required")
	}
	if opts.Rows == 0 {
		opts.Rows = 24
	}
	if opts.Cols == 0 {
		opts.Cols = 80
	}
	if opts.RingSize <= 0 {
		opts.RingSize = 4 << 20
	}
	if opts.InputQueue <= 0 {
		opts.InputQueue = 1 << 20
	}
	if opts.KillGrace <= 0 {
		opts.KillGrace = 5 * time.Second
	}
	if opts.ReapTimeout <= 0 {
		opts.ReapTimeout = 10 * time.Second
	}

	logSess, err := logging.Open(logging.Config{Dir: filepath.Join(opts.LogDir, opts.Name)})
	if err != nil {
		return nil, fmt.Errorf("daemon: open log: %w", err)
	}

	cmd := exec.Command(opts.Agent.Command, opts.Agent.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = childEnv(opts.Agent.Env, opts.Name, opts.SocketPath)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: opts.Rows, Cols: opts.Cols})
	if err != nil {
		logSess.Close()
		return nil, fmt.Errorf("daemon: spawn %s: %w", opts.Agent.Command, err)
	}

	s := &Session{
		name:       opts.Name,
		agentName:  opts.AgentName,
		worktree:   opts.Worktree,
		agent:      opts.Agent,
		log:        logSess,
		ring:       NewRing(opts.RingSize),
		status:     NewStatusMachine(),
		ptmx:       ptmx,
		cmd:        cmd,
		grace:      opts.KillGrace,
		reap:       opts.ReapTimeout,
		inputLimit: opts.InputQueue,
		screen:     emulator.New(int(opts.Cols), int(opts.Rows)),
		input:      make(chan []byte, 256),
		outputSig:  make(chan struct{}, 1),
		statusSig:  make(chan struct{}, 1),
		done:       make(chan struct{}),
		pid:        cmd.Process.Pid,
		pgid:       cmd.Process.Pid, // setsid makes the child its own group leader
	}
	if detector, err := agent.NewDetector(opts.Agent); err == nil {
		s.detector = detector
	}
	// Answer terminal queries from the screen model only while no client is
	// attached: an attached writer means the real terminal answers, and
	// double answers would corrupt the agent's display.
	s.screen.SetResponseHandler(func(resp []byte) {
		if s.writerAttached.Load() {
			return
		}
		_, _ = s.Write(resp)
	})
	if marker, ok := procStart(s.pid); ok {
		s.startMarker = marker
	}

	go s.readLoop()
	go s.inputLoop()
	go s.waitLoop()
	return s, nil
}

// Name returns the session name.
func (s *Session) Name() string { return s.name }

// AgentName returns the configured agent name.
func (s *Session) AgentName() string { return s.agentName }

// Worktree returns the session worktree path (empty if none).
func (s *Session) Worktree() string { return s.worktree }

// SetWriterAttached records whether a client is attached as the input
// writer; while one is, terminal query answers come from the real terminal.
func (s *Session) SetWriterAttached(attached bool) { s.writerAttached.Store(attached) }

// Agent returns the agent definition the session runs.
func (s *Session) Agent() config.Agent { return s.agent }

// PID returns the agent process id.
func (s *Session) PID() int { return s.pid }

// StartMarker returns the recorded process start marker (empty if unknown).
func (s *Session) StartMarker() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startMarker
}

// Status returns the current status.
func (s *Session) Status() Status { return s.status.Current() }

// StatusMachine exposes the status machine for the detection layer.
func (s *Session) StatusMachine() *StatusMachine { return s.status }

// Ring returns the replay ring.
func (s *Session) Ring() *Ring { return s.ring }

// Log returns the session log writer.
func (s *Session) Log() *logging.Session { return s.log }

// Done is closed when the agent process has exited and been reaped.
func (s *Session) Done() <-chan struct{} { return s.done }

// OutputSignal pokes once per output chunk (coalesced).
func (s *Session) OutputSignal() <-chan struct{} { return s.outputSig }

// StatusSignal pokes when the status changes (coalesced).
func (s *Session) StatusSignal() <-chan struct{} { return s.statusSig }

// ExitCode returns the agent's exit code once Done is closed.
func (s *Session) ExitCode() (int, error) {
	select {
	case <-s.done:
	default:
		return 0, errors.New("daemon: session still running")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode, s.waitErr
}

func (s *Session) readLoop() {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			s.ring.Write(chunk)
			s.log.Write(chunk)
			s.ring.SetDurable(s.log.DurableSeq())
			s.observe(chunk)
			s.poke(s.outputSig)
		}
		if err != nil {
			return
		}
	}
}

// observe feeds the screen model and applies the detector's verdict.
func (s *Session) observe(chunk []byte) {
	s.screenMu.Lock()
	s.screen.Write(chunk)
	_, rows := s.screen.Size()
	lines := s.screen.BottomLines(agent.BottomLines(s.agent, rows))
	s.screenMu.Unlock()

	if s.detector == nil {
		return
	}
	s.applyVerdict(s.detector.Evaluate(lines))
}

// applyVerdict maps a verdict onto the status machine. Only medium+ verdicts
// count; heuristic flips wait 500ms for stability and are spaced at least a
// second apart.
func (s *Session) applyVerdict(v agent.Verdict) {
	if v.Confidence < agent.ConfidenceMedium {
		return
	}
	var target Status
	switch v.State {
	case agent.StateBusy:
		target = StatusWorking
	case agent.StateWaiting:
		target = StatusWaiting
	default:
		return
	}

	s.mu.Lock()
	if time.Since(s.lastHeuristic) < time.Second {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	before := s.status.Current()
	gen, wait := s.status.Propose(target)
	if wait {
		time.AfterFunc(500*time.Millisecond, func() {
			if _, ok := s.status.Confirm(gen); ok {
				s.mu.Lock()
				s.lastHeuristic = time.Now()
				s.mu.Unlock()
				s.poke(s.statusSig)
			}
		})
		return
	}
	if s.status.Current() != before {
		s.mu.Lock()
		s.lastHeuristic = time.Now()
		s.mu.Unlock()
		s.poke(s.statusSig)
	}
}

func (s *Session) inputLoop() {
	for {
		select {
		case <-s.done:
			return
		case buf := <-s.input:
			if _, err := s.ptmx.Write(buf); err != nil {
				return
			}
			s.mu.Lock()
			s.inputPending -= len(buf)
			s.mu.Unlock()
		}
	}
}

func (s *Session) waitLoop() {
	err := s.cmd.Wait()

	s.mu.Lock()
	s.waitErr = err
	if s.cmd.ProcessState != nil {
		s.exitCode = s.cmd.ProcessState.ExitCode()
	}
	killed := s.killed
	s.mu.Unlock()

	status := StatusCrashed
	switch {
	case killed:
		status = StatusExited
	case err == nil:
		status = StatusDone
	}
	if s.status.Terminal(status) {
		s.poke(s.statusSig)
	}

	s.ptmx.Close()
	close(s.done)
}

func (s *Session) poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Write queues input for the agent without blocking. It returns
// ErrInputFull when the queue is full and ErrSessionClosed after the
// session ended.
func (s *Session) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	buf := make([]byte, len(p))
	copy(buf, p)

	s.mu.Lock()
	defer s.mu.Unlock()

	select {
	case <-s.done:
		return 0, ErrSessionClosed
	default:
	}
	if s.inputPending+len(buf) > s.inputLimit {
		return 0, ErrInputFull
	}
	select {
	case s.input <- buf:
		s.inputPending += len(buf)
		return len(p), nil
	default:
		return 0, ErrInputFull
	}
}

// Resize changes the PTY size and records it in the log index.
func (s *Session) Resize(cols, rows uint16) error {
	select {
	case <-s.done:
		return ErrSessionClosed
	default:
	}
	if err := pty.Setsize(s.ptmx, &pty.Winsize{Rows: rows, Cols: cols}); err != nil {
		return fmt.Errorf("daemon: resize: %w", err)
	}
	s.screenMu.Lock()
	s.screen.Resize(int(cols), int(rows))
	s.screenMu.Unlock()
	s.log.Resize(int(cols), int(rows))
	return nil
}

// Kill terminates the agent: SIGTERM to its process group, SIGKILL after the
// grace period. Identity is verified first; on mismatch nothing is
// signalled.
func (s *Session) Kill() error {
	select {
	case <-s.done:
		return nil
	default:
	}

	s.mu.Lock()
	pid, pgid, marker := s.pid, s.pgid, s.startMarker
	s.mu.Unlock()

	current, ok := procStart(pid)
	if !ok || (marker != "" && current != marker) {
		return fmt.Errorf("%w: pid %d", ErrIdentityMismatch, pid)
	}

	s.mu.Lock()
	if s.killed {
		s.mu.Unlock()
		return nil
	}
	s.killed = true
	s.mu.Unlock()

	if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("daemon: terminate: %w", err)
	}
	select {
	case <-s.done:
		return nil
	case <-time.After(s.grace):
	}

	if err := syscall.Kill(-pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("daemon: kill: %w", err)
	}
	select {
	case <-s.done:
		return nil
	case <-time.After(s.reap):
		return fmt.Errorf("%w: pid %d", ErrUnkillable, pid)
	}
}

// childEnv builds the agent environment: the daemon's base, then per-agent
// overrides, then the amux markers.
func childEnv(overrides map[string]string, name, socketPath string) []string {
	env := make(map[string]string, len(os.Environ())+len(overrides)+3)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	for k, v := range overrides {
		env[k] = v
	}
	env["TERM"] = "xterm-256color"
	env["AMUX_SESSION"] = name
	if socketPath != "" {
		env["AMUX_SOCKET"] = socketPath
	}

	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// procStart returns a kernel-provided start marker for pid, used to detect
// pid reuse. ok is false when the process is gone.
func procStart(pid int) (string, bool) {
	if stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		// comm may contain spaces and parentheses; fields resume after the
		// last ')'. Field 3 is the first after it, so starttime (field 22)
		// is index 19.
		if i := strings.LastIndexByte(string(stat), ')'); i >= 0 {
			fields := strings.Fields(string(stat[i+1:]))
			if len(fields) > 19 {
				return fields[19], true
			}
		}
		return "", false
	}

	// Non-Linux fallback (macOS): ps prints a stable start timestamp.
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", false
	}
	marker := strings.TrimSpace(string(out))
	return marker, marker != ""
}

// Orphans scans for live processes still carrying the session's
// AMUX_SESSION marker (best effort; Linux /proc only). The daemon itself is
// excluded.
func Orphans(name string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	self := os.Getpid()
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		environ, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		if err != nil {
			continue
		}
		for _, kv := range bytes.Split(environ, []byte{0}) {
			if string(kv) == "AMUX_SESSION="+name {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}
