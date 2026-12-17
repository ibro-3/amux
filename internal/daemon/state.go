package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MetaVersion is the current on-disk session schema version.
const MetaVersion = 1

// Meta is one session's persisted state - everything restore needs.
type Meta struct {
	Version      int       `json:"version"`
	Name         string    `json:"name"`
	Agent        string    `json:"agent"`
	Command      string    `json:"command"`
	Args         []string  `json:"args,omitempty"`
	Dir          string    `json:"dir"`
	RepoRoot     string    `json:"repo_root,omitempty"`
	Worktree     string    `json:"worktree,omitempty"`
	Branch       string    `json:"branch,omitempty"`
	BaseBranch   string    `json:"base_branch,omitempty"`
	BaseWorktree string    `json:"base_worktree,omitempty"`
	BaseCommit   string    `json:"base_commit,omitempty"`
	PID          int       `json:"pid,omitempty"`
	StartMarker  string    `json:"start_marker,omitempty"`
	Status       Status    `json:"status"`
	ExitCode     int       `json:"exit_code,omitempty"`
	Cols         uint16    `json:"cols,omitempty"`
	Rows         uint16    `json:"rows,omitempty"`
	ResumeArgs   []string  `json:"resume_args,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

// Problem is one session record that could not be loaded cleanly.
type Problem struct {
	Name        string
	Err         error
	Quarantined bool
}

// Store persists session metadata under <stateDir>/sessions.
type Store struct {
	root string
}

// NewStore returns a store rooted at stateDir.
func NewStore(stateDir string) *Store {
	return &Store{root: filepath.Join(stateDir, "sessions")}
}

func (st *Store) dir(name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\") {
		return "", fmt.Errorf("daemon: invalid session name %q", name)
	}
	return filepath.Join(st.root, name), nil
}

// Save writes m atomically.
func (st *Store) Save(m Meta) error {
	dir, err := st.dir(m.Name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("daemon: create state dir: %w", err)
	}
	m.Version = MetaVersion
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("daemon: marshal meta: %w", err)
	}
	return writeFileAtomic(filepath.Join(dir, "meta.json"), data, 0o600)
}

// Load reads one session record.
func (st *Store) Load(name string) (Meta, error) {
	dir, err := st.dir(name)
	if err != nil {
		return Meta{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}, fmt.Errorf("daemon: parse session %q: %w", name, err)
	}
	return m, nil
}

// Remove deletes a session record.
func (st *Store) Remove(name string) error {
	dir, err := st.dir(name)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// List loads every record. Unreadable records are reported; ones with invalid
// JSON are quarantined (renamed) so the rest can proceed. Records with a
// different schema version are reported but left untouched.
func (st *Store) List() ([]Meta, []Problem) {
	entries, err := os.ReadDir(st.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, []Problem{{Err: err}}
	}

	var metas []Meta
	var problems []Problem
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		m, err := st.Load(name)
		switch {
		case err == nil && m.Version == MetaVersion:
			metas = append(metas, m)
		case err == nil && m.Version < MetaVersion:
			problems = append(problems, Problem{Name: name, Err: fmt.Errorf("daemon: session %q has old schema v%d", name, m.Version)})
		case err == nil:
			problems = append(problems, Problem{Name: name, Err: fmt.Errorf("daemon: session %q has newer schema v%d (upgrade amux or run --discard)", name, m.Version)})
		case errors.Is(err, os.ErrNotExist):
			continue // empty session dir
		default:
			qerr := quarantine(filepath.Join(st.root, name, "meta.json"))
			problems = append(problems, Problem{Name: name, Err: err, Quarantined: qerr == nil})
		}
	}
	return metas, problems
}

// quarantine renames an unreadable record aside so it never blocks startup.
func quarantine(path string) error {
	return os.Rename(path, fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix()))
}

// ProcessAlive reports whether the recorded process still exists with the
// recorded identity.
func (m Meta) ProcessAlive() bool {
	if m.PID <= 0 {
		return false
	}
	current, ok := procStart(m.PID)
	if !ok {
		return false
	}
	return m.StartMarker == "" || current == m.StartMarker
}

// Reconcile adjusts a persisted record after a daemon restart. The second
// result reports whether the process is still alive: an orphan we can never
// reattach to.
func (m Meta) Reconcile() (Meta, bool) {
	alive := m.ProcessAlive()
	if m.Status.IsTerminal() {
		return m, alive
	}
	if alive {
		return m, true
	}
	m.Status = StatusCrashed
	return m, false
}

// writeFileAtomic writes data via a temp file, fsync, rename and directory
// fsync, so a crash never leaves a torn file in place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("daemon: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return fmt.Errorf("daemon: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("daemon: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("daemon: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("daemon: close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("daemon: rename temp: %w", err)
	}
	tmpName = "" // renamed; nothing to clean up

	dirFd, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("daemon: open dir for sync: %w", err)
	}
	defer dirFd.Close()
	if err := dirFd.Sync(); err != nil {
		return fmt.Errorf("daemon: sync dir: %w", err)
	}
	return nil
}
