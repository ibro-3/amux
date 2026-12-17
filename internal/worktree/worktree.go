// Package worktree manages per-session git worktrees: creation, close,
// merge and removal.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Repo is a git repository amux can create worktrees in.
type Repo struct {
	// Root is the top-level working tree directory.
	Root string
}

// Worktree is one session's worktree.
type Worktree struct {
	Name       string
	Root       string
	Path       string
	Branch     string
	BaseBranch string
	BaseCommit string
}

// Open discovers the repository containing dir. Bare repositories are
// rejected: worktrees need a working tree.
func Open(ctx context.Context, dir string) (*Repo, error) {
	root, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("worktree: %s is not a git repository: %w", dir, err)
	}
	bare, err := git(ctx, dir, "rev-parse", "--is-bare-repository")
	if err == nil && bare == "true" {
		return nil, errors.New("worktree: bare repositories are not supported")
	}
	return &Repo{Root: root}, nil
}

// Head returns the current branch and commit. Detached HEAD and unborn
// branches are errors: a session needs a branch to branch from.
func (r *Repo) Head(ctx context.Context) (branch, commit string, err error) {
	branch, err = git(ctx, r.Root, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || branch == "" {
		return "", "", errors.New("worktree: HEAD is detached; check out a branch first")
	}
	commit, err = git(ctx, r.Root, "rev-parse", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("worktree: repository has no commits yet: %w", err)
	}
	return branch, commit, nil
}

// Create adds a worktree for the session with a new branch from HEAD. On
// failure nothing is left behind.
func (r *Repo) Create(ctx context.Context, name string) (Worktree, error) {
	if err := ValidateName(name); err != nil {
		return Worktree{}, err
	}
	baseBranch, baseCommit, err := r.Head(ctx)
	if err != nil {
		return Worktree{}, err
	}

	path := Path(r.Root, name)
	if _, err := os.Lstat(path); err == nil {
		return Worktree{}, fmt.Errorf("worktree: %s already exists", path)
	}

	// Drop registrations whose directories vanished by hand.
	if _, err := git(ctx, r.Root, "worktree", "prune"); err != nil {
		return Worktree{}, err
	}

	branch := Branch(name)
	if _, err := git(ctx, r.Root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		return Worktree{}, fmt.Errorf("worktree: branch %s already exists", branch)
	}

	if _, err := git(ctx, r.Root, "worktree", "add", "-b", branch, path, baseCommit); err != nil {
		// Roll back a half-created worktree or branch.
		_, _ = git(ctx, r.Root, "worktree", "remove", "--force", path)
		_, _ = git(ctx, r.Root, "branch", "-D", branch)
		return Worktree{}, fmt.Errorf("worktree: create %q: %w", name, err)
	}

	return Worktree{
		Name:       name,
		Root:       r.Root,
		Path:       path,
		Branch:     branch,
		BaseBranch: baseBranch,
		BaseCommit: baseCommit,
	}, nil
}

// git runs one git command in dir and returns trimmed stdout.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}
