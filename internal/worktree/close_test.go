package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func session(t *testing.T, r *Repo, name string) Worktree {
	t.Helper()
	wt, err := r.Create(context.Background(), name)
	if err != nil {
		t.Fatalf("Create(%s): %v", name, err)
	}
	return wt
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func commitAll(t *testing.T, dir, msg string) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", msg}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	cmd.Dir = repo
	return cmd.Run() == nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestMergeClean(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "agent.txt", "work\n")
	commitAll(t, wt.Path, "agent change")

	res, err := Close(ctx, wt, CloseOptions{Action: ActionMerge})
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if res.Commit != "" {
		t.Errorf("commit = %q, want empty (nothing was dirty)", res.Commit)
	}
	if !exists(filepath.Join(root, "agent.txt")) {
		t.Error("merged file missing from base worktree")
	}
	if exists(wt.Path) {
		t.Error("worktree still exists after merge")
	}
	if branchExists(t, root, wt.Branch) {
		t.Error("branch still exists after merge")
	}
}

func TestMergeUncommittedWIP(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "wip.txt", "not committed\n")

	res, err := Close(ctx, wt, CloseOptions{Action: ActionMerge})
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if res.Commit == "" {
		t.Error("no WIP commit was recorded")
	}
	if !exists(filepath.Join(root, "wip.txt")) {
		t.Error("WIP file not merged into base")
	}
}

func TestMergeConflict(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "file.txt", "agent version\n")
	commitAll(t, wt.Path, "agent edit")
	writeFile(t, root, "file.txt", "base version\n")
	commitAll(t, root, "base edit")

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionMerge}); err == nil {
		t.Fatal("conflicting merge succeeded")
	}
	if !exists(wt.Path) {
		t.Error("worktree removed despite conflict")
	}
	// The base worktree must not be left mid-merge.
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("base worktree dirty after abort: %q", out)
	}
	verify := exec.Command("git", "rev-parse", "-q", "--verify", "MERGE_HEAD")
	verify.Dir = root
	if verify.Run() == nil {
		t.Error("base worktree still has MERGE_HEAD")
	}
}

func TestMergeBaseDirty(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "agent.txt", "work\n")
	commitAll(t, wt.Path, "agent change")
	writeFile(t, root, "dirty.txt", "uncommitted\n")

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionMerge}); err == nil {
		t.Fatal("merge succeeded with a dirty base worktree")
	}
	if !exists(wt.Path) {
		t.Error("worktree removed despite failure")
	}
}

func TestMergeBaseNotCheckedOut(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "agent.txt", "work\n")
	commitAll(t, wt.Path, "agent change")

	cmd := exec.Command("git", "checkout", "-b", "other")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionMerge}); err == nil {
		t.Fatal("merge succeeded with the base branch checked out nowhere")
	}
	if !exists(wt.Path) {
		t.Error("worktree removed despite failure")
	}
}

func TestRemoveRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "agent.txt", "committed\n")
	commitAll(t, wt.Path, "agent change")
	writeFile(t, wt.Path, "untracked.txt", "loose\n")

	res, err := Close(ctx, wt, CloseOptions{Action: ActionRemove})
	if err == nil {
		t.Fatal("remove without confirmation succeeded")
	}
	if len(res.DestroyedCommits) == 0 {
		t.Error("destroyed commits were not reported")
	}
	if !strings.Contains(err.Error(), "agent.txt") && !strings.Contains(err.Error(), "untracked.txt") {
		t.Errorf("error does not list what would be lost: %v", err)
	}
	if !exists(wt.Path) {
		t.Error("worktree removed despite refusal")
	}

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionRemove, Confirmed: true}); err != nil {
		t.Fatalf("confirmed remove: %v", err)
	}
	if exists(wt.Path) {
		t.Error("worktree still exists after confirmed remove")
	}
	if branchExists(t, root, wt.Branch) {
		t.Error("branch still exists after confirmed remove")
	}
}

func TestRemoveListsIgnoredFiles(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	writeFile(t, root, ".gitignore", "*.env\n")
	commitAll(t, root, "ignore env")
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "secret.env", "x\n")

	_, err := Close(ctx, wt, CloseOptions{Action: ActionRemove})
	if err == nil {
		t.Fatal("remove with ignored files succeeded without confirmation")
	}
	if !strings.Contains(err.Error(), "secret.env") {
		t.Errorf("error does not list the ignored file: %v", err)
	}
}

func TestMergeIgnoredRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	writeFile(t, root, ".gitignore", "*.env\n")
	commitAll(t, root, "ignore env")
	r := openRepo(t, root)
	wt := session(t, r, "one")

	writeFile(t, wt.Path, "agent.txt", "work\n")
	commitAll(t, wt.Path, "agent change")
	writeFile(t, wt.Path, "secret.env", "x\n")

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionMerge}); err == nil {
		t.Fatal("merge removed a worktree with ignored files without confirmation")
	}
	if !exists(wt.Path) {
		t.Error("worktree removed despite refusal")
	}

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionMerge, Confirmed: true}); err != nil {
		t.Fatalf("confirmed merge: %v", err)
	}
	if exists(wt.Path) {
		t.Error("worktree still exists after confirmed merge")
	}
}

func TestKeep(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)
	wt := session(t, r, "one")

	if _, err := Close(ctx, wt, CloseOptions{Action: ActionKeep}); err != nil {
		t.Fatalf("Close keep: %v", err)
	}
	if !exists(wt.Path) {
		t.Error("keep removed the worktree")
	}
	if !branchExists(t, root, wt.Branch) {
		t.Error("keep removed the branch")
	}
}
