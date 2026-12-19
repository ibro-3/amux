package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/ibro-3/amux/internal/agent"
	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/logging"
	"github.com/ibro-3/amux/internal/protocol"
)

// DefaultWindow is the per-subscription flow-control window in bytes.
const DefaultWindow = 1 << 20

// SessionInfo is the JSON view of a session for `amux ls` and the TUI.
type SessionInfo struct {
	Name     string `json:"name"`
	Agent    string `json:"agent"`
	Status   Status `json:"status"`
	PID      int    `json:"pid"`
	Worktree string `json:"worktree,omitempty"`
}

// writerRef is the client currently allowed to send input to a session.
type writerRef struct {
	client *client
	stream uint16
}

// Server is the amux daemon: it owns sessions and serves clients over a
// unix socket.
type Server struct {
	cfg      config.Config
	stateDir string
	build    string
	window   int64
	store    *Store

	ln         net.Listener
	socketPath string
	lock       *os.File

	mu         sync.Mutex
	sessions   map[string]*Session
	clients    map[*client]struct{}
	writers    map[string]writerRef
	watchers   map[string]chan struct{}
	nextStream uint16
	closed     bool

	done chan struct{}
}

// New returns a daemon server for cfg. build is reported during HELLO.
func New(cfg config.Config, stateDir, build string) *Server {
	return &Server{
		cfg:      cfg,
		stateDir: stateDir,
		build:    build,
		window:   DefaultWindow,
		store:    NewStore(stateDir),
		sessions: make(map[string]*Session),
		clients:  make(map[*client]struct{}),
		writers:  make(map[string]writerRef),
		watchers: make(map[string]chan struct{}),
		done:     make(chan struct{}),
	}
}

// StateDir returns the daemon state directory.
func (s *Server) StateDir() string { return s.stateDir }

// SocketPath returns the bound socket path (valid after Listen).
func (s *Server) SocketPath() string { return s.socketPath }

// Listen binds the socket, enforcing a single daemon per state directory
// and a 0700/0600 trust boundary.
func (s *Server) Listen() error {
	if err := os.MkdirAll(s.stateDir, 0o700); err != nil {
		return fmt.Errorf("daemon: create state dir: %w", err)
	}
	if err := os.Chmod(s.stateDir, 0o700); err != nil {
		return fmt.Errorf("daemon: secure state dir: %w", err)
	}

	lock, err := os.OpenFile(filepath.Join(s.stateDir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("daemon: open lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return fmt.Errorf("daemon: another daemon is running for %s: %w", s.stateDir, err)
	}
	s.lock = lock

	path, err := DefaultSocketPath()
	if err != nil {
		return err
	}
	// We hold the lock, so a leftover socket belongs to a dead daemon.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("daemon: remove stale socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("daemon: listen: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return fmt.Errorf("daemon: secure socket: %w", err)
	}
	s.ln = ln
	s.socketPath = path

	if err := os.WriteFile(filepath.Join(s.stateDir, "socket.path"), []byte(path), 0o600); err != nil {
		return fmt.Errorf("daemon: write socket path: %w", err)
	}
	return nil
}

// DefaultSocketPath returns a short, user-only socket path.
func DefaultSocketPath() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, fmt.Sprintf("amux-%d", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("daemon: create socket dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("daemon: secure socket dir: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("daemon: socket dir %s is not a directory owned by the current user", dir)
	}
	path := filepath.Join(dir, "daemon.sock")
	if len(path) > 100 {
		return "", fmt.Errorf("daemon: socket path too long (%d bytes, max 100): %s", len(path), path)
	}
	return path, nil
}

// Serve accepts connections until Close.
func (s *Server) Serve() error {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.done:
				return nil
			default:
			}
			return fmt.Errorf("daemon: accept: %w", err)
		}
		uc, ok := conn.(*net.UnixConn)
		if !ok {
			conn.Close()
			continue
		}
		if err := checkPeer(uc); err != nil {
			conn.Close()
			continue
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	c := newClient(s, conn)
	s.mu.Lock()
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	c.serve()
}

// Close stops the daemon: it closes the listener, ends clients, kills
// sessions and releases the lock.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.done)
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	sessions := make([]*Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	for _, c := range clients {
		c.close()
	}
	var errs []error
	for name, sess := range sessions {
		if err := sess.Kill(); err != nil && !errors.Is(err, ErrIdentityMismatch) {
			errs = append(errs, err)
		}
		// Let the exit watcher finish its state write before returning.
		s.mu.Lock()
		watcher := s.watchers[sess.Name()]
		delete(s.watchers, sess.Name())
		s.mu.Unlock()
		if watcher != nil {
			select {
			case <-watcher:
			case <-time.After(2 * time.Second):
			}
		}
		_ = name
	}
	if s.ln != nil {
		s.ln.Close()
		os.Remove(s.socketPath)
		// Leave no empty per-user runtime dir behind.
		os.Remove(filepath.Dir(s.socketPath))
	}
	if s.lock != nil {
		s.lock.Close()
	}
	return errors.Join(errs...)
}

func (s *Server) removeClient(c *client) {
	s.mu.Lock()
	delete(s.clients, c)
	for name, w := range s.writers {
		if w.client == c {
			delete(s.writers, name)
			if sess, ok := s.sessions[name]; ok {
				sess.SetWriterAttached(false)
			}
		}
	}
	s.mu.Unlock()
}

// session returns a session by name.
func (s *Server) session(name string) (*Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[name]
	return sess, ok
}

// list returns session info sorted by name.
func (s *Server) list() []SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SessionInfo, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, SessionInfo{Name: sess.Name(), Agent: sess.AgentName(), Status: sess.Status(), PID: sess.PID(), Worktree: sess.Worktree()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// broadcast fans an event out to every connected client.
func (s *Server) broadcast(ev protocol.Event) {
	f, err := frameOf(protocol.TypeEvent, ev)
	if err != nil {
		return
	}
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.sendCtrl(f)
	}
}

// frameOf marshals v into a frame of the given type.
func frameOf(t protocol.FrameType, v any) (protocol.Frame, error) {
	payload, err := json.Marshal(v)
	if err != nil {
		return protocol.Frame{}, fmt.Errorf("daemon: marshal %T: %w", v, err)
	}
	return protocol.Frame{Type: t, Payload: payload}, nil
}

// sessionKey derives the fixed-size wire id for a session name.
func sessionKey(name string) [protocol.SessionIDLen]byte {
	sum := sha256.Sum256([]byte(name))
	var id [protocol.SessionIDLen]byte
	copy(id[:], sum[:])
	return id
}

// ---- request handling ----

type sessionParams struct {
	Name string `json:"name"`
}

type newParams struct {
	Agent        string `json:"agent"`
	Name         string `json:"name"`
	Dir          string `json:"dir"`
	Prompt       string `json:"prompt"`
	RepoRoot     string `json:"repo_root"`
	Worktree     string `json:"worktree"`
	Branch       string `json:"branch"`
	BaseBranch   string `json:"base_branch"`
	BaseWorktree string `json:"base_worktree"`
	BaseCommit   string `json:"base_commit"`
	Resume       bool   `json:"resume"`
}

type inputParams struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

type resizeParams struct {
	Name string `json:"name"`
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

type subscribeParams struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Force bool   `json:"force"`
}

type subscribeResult struct {
	Stream uint16 `json:"stream"`
	Kind   string `json:"kind"`
	From   uint64 `json:"from"`
	Key    string `json:"key"`
}

// daemonInfo is the `daemon.info` result.
type daemonInfo struct {
	PID      int    `json:"pid"`
	Version  string `json:"version"`
	Sessions int    `json:"sessions"`
}

func (s *Server) handleRequest(c *client, req protocol.Request) {
	var result any
	var reqErr error
	var stopAfter bool

	switch req.Method {
	case "daemon.info":
		s.mu.Lock()
		result = daemonInfo{PID: os.Getpid(), Version: s.build, Sessions: len(s.sessions)}
		s.mu.Unlock()

	case "daemon.stop":
		var p struct {
			Force bool `json:"force"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &p); err != nil {
				reqErr = err
				break
			}
		}
		s.mu.Lock()
		live := len(s.sessions)
		s.mu.Unlock()
		if live > 0 && !p.Force {
			reqErr = fmt.Errorf("daemon: %d live sessions; use --force to kill them", live)
		} else {
			stopAfter = true
		}

	case "session.list":
		result = s.list()

	case "session.new":
		var p newParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			reqErr = err
			break
		}
		result, reqErr = s.newSession(p)

	case "session.input":
		var p inputParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			reqErr = err
			break
		}
		reqErr = s.input(c, p)

	case "session.resize":
		var p resizeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			reqErr = err
			break
		}
		reqErr = s.resize(c, p)

	case "session.subscribe":
		var p subscribeParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			reqErr = err
			break
		}
		result, reqErr = s.subscribe(c, p)

	case "session.kill":
		var p sessionParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			reqErr = err
			break
		}
		reqErr = s.kill(p.Name)

	default:
		reqErr = fmt.Errorf("daemon: unknown method %q", req.Method)
	}

	resp := protocol.Response{ID: req.ID}
	if reqErr != nil {
		resp.Error = &protocol.Error{Code: errorCode(reqErr), Message: reqErr.Error()}
	} else if result != nil {
		raw, err := json.Marshal(result)
		if err != nil {
			resp.Error = &protocol.Error{Code: "internal", Message: err.Error()}
		} else {
			resp.Result = raw
		}
	}
	if f, err := frameOf(protocol.TypeJSON, resp); err == nil {
		c.sendCtrl(f)
	}
	if stopAfter {
		go s.Close()
	}
}

func errorCode(err error) string {
	switch {
	case errors.Is(err, ErrInputFull):
		return "input_full"
	case errors.Is(err, ErrIdentityMismatch):
		return "identity_mismatch"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	case errors.Is(err, errNotWriter):
		return "not_writer"
	}
	return "error"
}

var errNotWriter = errors.New("daemon: not the attach writer")

func (s *Server) newSession(p newParams) (SessionInfo, error) {
	if p.Dir == "" {
		return SessionInfo{}, errors.New("daemon: dir is required")
	}
	def, err := agent.Resolve(p.Agent, s.cfg)
	if err != nil {
		return SessionInfo{}, err
	}
	if p.Resume && len(def.ResumeArgs) > 0 {
		def.Args = append(def.Args, def.ResumeArgs...)
	}

	s.mu.Lock()
	name := p.Name
	if name == "" {
		for i := 1; ; i++ {
			candidate := fmt.Sprintf("%s-%d", p.Agent, i)
			if _, taken := s.sessions[candidate]; !taken {
				name = candidate
				break
			}
		}
	}
	if _, taken := s.sessions[name]; taken {
		s.mu.Unlock()
		return SessionInfo{}, fmt.Errorf("daemon: session %q already exists", name)
	}
	sess, err := Spawn(Options{
		Name:       name,
		AgentName:  p.Agent,
		Agent:      def,
		Dir:        p.Dir,
		Worktree:   p.Worktree,
		LogDir:     filepath.Join(s.stateDir, "logs"),
		SocketPath: s.socketPath,
	})
	if err != nil {
		s.mu.Unlock()
		return SessionInfo{}, err
	}
	s.sessions[name] = sess
	s.mu.Unlock()

	if err := s.store.Save(Meta{
		Name:         name,
		Agent:        p.Agent,
		Command:      def.Command,
		Args:         def.Args,
		Dir:          p.Dir,
		RepoRoot:     p.RepoRoot,
		Worktree:     p.Worktree,
		Branch:       p.Branch,
		BaseBranch:   p.BaseBranch,
		BaseWorktree: p.BaseWorktree,
		BaseCommit:   p.BaseCommit,
		PID:          sess.PID(),
		StartMarker:  sess.StartMarker(),
		Status:       sess.Status(),
		ResumeArgs:   def.ResumeArgs,
		CreatedAt:    time.Now(),
	}); err != nil {
		return SessionInfo{}, fmt.Errorf("daemon: persist session: %w", err)
	}

	if p.Prompt != "" {
		// v0.1 sends immediately; ready detection refines this later.
		if _, err := sess.Write([]byte(p.Prompt + "\r")); err != nil {
			return SessionInfo{}, fmt.Errorf("daemon: send prompt: %w", err)
		}
	}
	watcher := make(chan struct{})
	s.mu.Lock()
	s.watchers[name] = watcher
	s.mu.Unlock()
	go s.watchExit(sess, watcher)
	s.broadcast(protocol.Event{Session: name, Kind: logging.EventSessionCreated})

	return SessionInfo{Name: name, Agent: p.Agent, Status: sess.Status(), PID: sess.PID()}, nil
}

// watchExit persists the final status and broadcasts the exit; crashed
// sessions stay listed until they are closed so their worktrees can be
// cleaned up. watcher is closed when the watcher is finished, so kill can
// order its state removal after it.
func (s *Server) watchExit(sess *Session, watcher chan struct{}) {
	defer close(watcher)
	<-sess.Done()
	if m, err := s.store.Load(sess.Name()); err == nil {
		m.Status = sess.Status()
		if code, err := sess.ExitCode(); err == nil {
			m.ExitCode = code
		}
		if err := s.store.Save(m); err != nil {
			slog.Warn("persist session exit", "session", sess.Name(), "err", err)
		}
	}
	s.broadcast(protocol.Event{Session: sess.Name(), Kind: logging.EventProcessExited, Payload: mustJSON(map[string]any{"status": sess.Status()})})
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

func (s *Server) input(c *client, p inputParams) error {
	sess, ok := s.session(p.Name)
	if !ok {
		return fmt.Errorf("daemon: session %q: %w", p.Name, os.ErrNotExist)
	}
	if !s.isWriter(c, p.Name) {
		return errNotWriter
	}
	_, err := sess.Write(p.Data)
	return err
}

func (s *Server) resize(c *client, p resizeParams) error {
	sess, ok := s.session(p.Name)
	if !ok {
		return fmt.Errorf("daemon: session %q: %w", p.Name, os.ErrNotExist)
	}
	if !s.isWriter(c, p.Name) {
		return errNotWriter
	}
	return sess.Resize(p.Cols, p.Rows)
}

func (s *Server) isWriter(c *client, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.writers[name]
	// With no attached writer there is nobody to interleave with, so
	// scripted input (amux send) is allowed.
	return !ok || w.client == c
}

func (s *Server) subscribe(c *client, p subscribeParams) (subscribeResult, error) {
	sess, ok := s.session(p.Name)
	if !ok {
		return subscribeResult{}, fmt.Errorf("daemon: session %q: %w", p.Name, os.ErrNotExist)
	}

	kind := protocol.KindPreview
	switch p.Kind {
	case "", "preview":
	case "viewer":
		kind = protocol.KindViewer
	case "attach":
		kind = protocol.KindAttach
	default:
		return subscribeResult{}, fmt.Errorf("daemon: unknown subscription kind %q", p.Kind)
	}

	s.mu.Lock()
	stream := s.nextStream
	s.nextStream++
	effective := kind
	if kind == protocol.KindAttach {
		if old, taken := s.writers[p.Name]; taken && old.client != c {
			if p.Force {
				if f, err := frameOf(protocol.TypeEvent, protocol.Event{Session: p.Name, Kind: "attach.demoted"}); err == nil {
					old.client.sendCtrl(f)
				}
			} else {
				effective = protocol.KindViewer
			}
		}
		if effective == protocol.KindAttach {
			s.writers[p.Name] = writerRef{client: c, stream: stream}
			sess.SetWriterAttached(true)
		}
	}
	s.mu.Unlock()

	start, _ := sess.Ring().Range()
	id := protocol.Subscription{
		Kind:    effective,
		Stream:  stream,
		Session: sessionKey(p.Name),
	}
	sub := newSubscription(id, sess, c, s.window)
	// Begin at the oldest retained byte: the retained window is the replay.
	sub.sent = start
	sub.acked = start

	c.mu.Lock()
	c.subs[stream] = sub
	c.mu.Unlock()

	go sub.run()
	return subscribeResult{Stream: stream, Kind: effective.String(), From: start, Key: hex.EncodeToString(id.Session[:])}, nil
}

func (s *Server) kill(name string) error {
	sess, ok := s.session(name)
	if !ok {
		return fmt.Errorf("daemon: session %q: %w", name, os.ErrNotExist)
	}
	if err := sess.Kill(); err != nil {
		return err
	}

	s.mu.Lock()
	delete(s.sessions, name)
	delete(s.writers, name)
	watcher := s.watchers[name]
	delete(s.watchers, name)
	s.mu.Unlock()

	// The exit watcher may still be writing meta.json; wait so Remove is last.
	if watcher != nil {
		<-watcher
	}
	if err := s.store.Remove(name); err != nil {
		slog.Warn("remove session state", "session", name, "err", err)
	}

	s.mu.Lock()
	for c := range s.clients {
		c.mu.Lock()
		for stream, sub := range c.subs {
			if sub.sess == sess {
				sub.stop()
				delete(c.subs, stream)
			}
		}
		c.mu.Unlock()
	}
	s.mu.Unlock()

	s.broadcast(protocol.Event{Session: name, Kind: logging.EventSessionRemoved})
	return nil
}
