package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrNeedsConfirmation is returned when an action would destroy data and
// CloseOptions.Confirmed was not set.
var ErrNeedsConfirmation = errors.New("worktree: confirmation required")

// Action is what to do with a session's worktree on close.
type Action string

const (
	// ActionMerge commits any WIP, merges the session branch into its base
	// branch, then removes the worktree and branch.
	ActionMerge Action = "merge"
	// ActionKeep leaves the worktree and branch untouched.
	ActionKeep Action = "keep"
	// ActionRemove discards the worktree and branch after confirmation.
	ActionRemove Action = "remove"
)

// CloseOptions configure a worktree close.
type CloseOptions struct {
	Action Action
	// Confirmed means the caller showed the user the destruction listing
	// (dirty files, ignored files, commits that would be lost) and got a
	// yes. Without it, anything destructive is refused.
	Confirmed bool
}

// CloseResult reports what happened.
type CloseResult struct {
	// Commit is the WIP commit created before merging, if any.
	Commit string
	// DestroyedCommits are commits that only lived on the session branch
	// and become unreachable after a remove.
	DestroyedCommits []string
}

// Close applies the action to a finished session's worktree. The agent
// must already be stopped. Merge never discards work; remove refuses to
// proceed while anything would be lost unless Confirmed is set.
func Close(ctx context.Context, wt Worktree, opts CloseOptions) (CloseResult, error) {
	switch opts.Action {
	case ActionKeep:
		return CloseResult{}, nil
	case ActionMerge:
		return mergeClose(ctx, wt, opts)
	case ActionRemove:
		return removeClose(ctx, wt, opts)
	default:
		return CloseResult{}, fmt.Errorf("worktree: unknown close action %q", opts.Action)
	}
}

func mergeClose(ctx context.Context, wt Worktree, opts CloseOptions) (CloseResult, error) {
	var res CloseResult
	if _, err := os.Stat(wt.Path); err != nil {
		return res, fmt.Errorf("worktree: %s: %w", wt.Path, err)
	}

	// Commit everything the agent left behind (tracked + untracked,
	// ignored excluded).
	if _, err := git(ctx, wt.Path, "add", "-A"); err != nil {
		return res, err
	}
	status, err := git(ctx, wt.Path, "status", "--porcelain")
	if err != nil {
		return res, err
	}
	if status != "" {
		if _, err := git(ctx, wt.Path, "commit", "-m", "amux: "+wt.Name+" WIP"); err != nil {
			return res, err
		}
		head, err := git(ctx, wt.Path, "rev-parse", "HEAD")
		if err != nil {
			return res, err
		}
		res.Commit = head
	}

	basePath, err := baseWorktreeFor(ctx, wt)
	if err != nil {
		return res, err
	}
	if err := requireClean(ctx, basePath); err != nil {
		return res, err
	}

	if _, err := git(ctx, basePath, "merge", "--no-edit", wt.Branch); err != nil {
		if _, mhErr := git(ctx, basePath, "rev-parse", "-q", "--verify", "MERGE_HEAD"); mhErr == nil {
			_, _ = git(ctx, basePath, "merge", "--abort")
			return res, fmt.Errorf("worktree: merge of %s into %s conflicted; merge aborted, %s kept. Resolve manually: cd %s && git merge %s",
				wt.Branch, wt.BaseBranch, wt.Path, basePath, wt.Branch)
		}
		return res, fmt.Errorf("worktree: merge failed: %w", err)
	}

	// Removing the worktree deletes ignored files too: list and confirm.
	ignored, err := ignoredFiles(ctx, wt.Path)
	if err != nil {
		return res, err
	}
	if len(ignored) > 0 && !opts.Confirmed {
		return res, fmt.Errorf("%w: %s contains ignored files that removal would delete:\n  %s\nre-run with confirmation to delete them",
			ErrNeedsConfirmation, wt.Path, strings.Join(ignored, "\n  "))
	}

	if _, err := git(ctx, basePath, "worktree", "remove", wt.Path); err != nil {
		return res, fmt.Errorf("worktree: merged, but removing %s failed: %w", wt.Path, err)
	}
	if _, err := git(ctx, basePath, "branch", "-d", wt.Branch); err != nil {
		return res, fmt.Errorf("worktree: merged, but deleting branch %s failed: %w", wt.Branch, err)
	}
	return res, nil
}

func removeClose(ctx context.Context, wt Worktree, opts CloseOptions) (CloseResult, error) {
	var res CloseResult
	if _, err := os.Stat(wt.Path); err != nil {
		return res, fmt.Errorf("worktree: %s: %w", wt.Path, err)
	}

	status, err := git(ctx, wt.Path, "status", "--porcelain", "--ignored")
	if err != nil {
		return res, err
	}
	logOut, err := git(ctx, wt.Root, "log", "--oneline", wt.BaseCommit+".."+wt.Branch)
	if err != nil {
		return res, err
	}
	if logOut != "" {
		res.DestroyedCommits = strings.Split(logOut, "\n")
	}

	if (status != "" || logOut != "") && !opts.Confirmed {
		diffstat, _ := git(ctx, wt.Path, "diff", "--stat", "HEAD")
		return res, fmt.Errorf("%w: removing %s would destroy:\n%s\n%s\ncommits:\n%s\nre-run with confirmation",
			ErrNeedsConfirmation, wt.Path, diffstat, status, logOut)
	}

	if _, err := git(ctx, wt.Root, "worktree", "remove", "--force", wt.Path); err != nil {
		return res, fmt.Errorf("worktree: remove %s: %w", wt.Path, err)
	}
	if _, err := git(ctx, wt.Root, "branch", "-D", wt.Branch); err != nil {
		return res, fmt.Errorf("worktree: removed %s but deleting branch %s failed: %w", wt.Path, wt.Branch, err)
	}
	return res, nil
}

// baseWorktreeFor finds the worktree that currently has the base branch
// checked out. Merging only ever happens there.
func baseWorktreeFor(ctx context.Context, wt Worktree) (string, error) {
	out, err := git(ctx, wt.Root, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	current := ""
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			current = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch "):
			if strings.TrimPrefix(line, "branch ") == "refs/heads/"+wt.BaseBranch {
				return current, nil
			}
		}
	}
	return "", fmt.Errorf("worktree: base branch %s is not checked out in any worktree; check it out and retry", wt.BaseBranch)
}

// requireClean refuses a base worktree with local changes or a merge in
// progress.
func requireClean(ctx context.Context, dir string) error {
	status, err := git(ctx, dir, "status", "--porcelain")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("worktree: base worktree %s is not clean; commit or stash first:\n%s", dir, status)
	}
	if _, err := git(ctx, dir, "rev-parse", "-q", "--verify", "MERGE_HEAD"); err == nil {
		return fmt.Errorf("worktree: base worktree %s has a merge in progress", dir)
	}
	return nil
}

// ignoredFiles lists files git ignores in dir (they are deleted with the
// worktree, so their loss needs confirmation).
func ignoredFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := git(ctx, dir, "status", "--porcelain", "--ignored")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "!! ") {
			files = append(files, strings.TrimPrefix(line, "!! "))
		}
	}
	return files, nil
}
