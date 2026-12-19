package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ibro-3/amux/internal/logging"
)

// Recover rebuilds session records from whatever is readable in the state
// dir, including quarantined files. It is best effort and never deletes
// anything.
func Recover(stateDir string) ([]Meta, []error) {
	root := filepath.Join(stateDir, "sessions")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, []error{err}
	}

	var metas []Meta
	var errs []error
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		var found *Meta
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), "meta.json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, f.Name()))
			if err != nil {
				errs = append(errs, err)
				continue
			}
			var m Meta
			if err := json.Unmarshal(data, &m); err != nil {
				errs = append(errs, fmt.Errorf("daemon: recover %s: %w", f.Name(), err))
				continue
			}
			found = &m
			break
		}
		if found == nil {
			continue
		}
		if found.Name == "" {
			found.Name = e.Name()
		}
		metas = append(metas, *found)
	}

	sort.Slice(metas, func(i, j int) bool { return metas[i].Name < metas[j].Name })
	return metas, errs
}

// Discard removes the persisted state after listing the worktrees recorded in
// it. With discardWorktrees those directories are removed too. The caller is
// responsible for showing the listing and confirming first.
func Discard(stateDir string, discardWorktrees bool) (worktrees []string, err error) {
	metas, _ := Recover(stateDir)
	seen := make(map[string]bool)
	for _, m := range metas {
		if m.Worktree != "" && !seen[m.Worktree] {
			seen[m.Worktree] = true
			worktrees = append(worktrees, m.Worktree)
		}
	}

	if discardWorktrees {
		for _, wt := range worktrees {
			if err := os.RemoveAll(wt); err != nil {
				return worktrees, fmt.Errorf("daemon: remove worktree %s: %w", wt, err)
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(stateDir, "sessions")); err != nil {
		return worktrees, fmt.Errorf("daemon: discard state: %w", err)
	}
	return worktrees, nil
}

// ReconcileState loads persisted sessions after a daemon restart. Live
// unknown processes are reported as orphans (never adopted); dead
// non-terminal ones become crashed. Updated records are saved back, and log
// retention runs against the same active set.
func (s *Server) ReconcileState() (problems []Problem, orphans []string) {
	metas, problems := s.store.List()

	active := make(map[string]bool, len(metas))
	for _, m := range metas {
		updated, orphan := m.Reconcile()
		if orphan {
			orphans = append(orphans, m.Name)
			active[m.Name] = true
		}
		if updated.Status != m.Status {
			if err := s.store.Save(updated); err != nil {
				problems = append(problems, Problem{Name: m.Name, Err: err})
			}
		}
	}

	if _, err := logging.Prune(filepath.Join(s.stateDir, "logs"), logging.PrunePolicy{
		KeepSessions: s.cfg.Defaults.RetentionSessions,
		KeepBytes:    s.cfg.Defaults.RetentionBytes,
		Active:       active,
	}); err != nil {
		problems = append(problems, Problem{Err: err})
	}
	return problems, orphans
}
