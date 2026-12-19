package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initRepo creates a temp git repo with one commit on main.
func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir
}

func openRepo(t *testing.T, dir string) *Repo {
	t.Helper()
	r, err := Open(context.Background(), dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r
}

func TestValidateName(t *testing.T) {
	valid := []string{"a", "one", "claude-1", "a1234567890123456789012345678901"}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{"", "One", "a_b", "-a", "a/../b", "a b", strings.Repeat("a", 33)}
	for _, name := range invalid {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", name)
		}
	}
}

func TestPathIsSibling(t *testing.T) {
	got := Path("/home/u/proj", "one")
	want := "/home/u/proj.worktrees/one"
	if got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
	if Branch("one") != "github.com/ibro-3/amux/one" {
		t.Errorf("Branch = %q", Branch("one"))
	}
}

func TestOpenNonRepo(t *testing.T) {
	if _, err := Open(context.Background(), t.TempDir()); err == nil {
		t.Error("Open succeeded outside a git repository")
	}
}

func TestOpenBareRepo(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "--bare")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, out)
	}
	if _, err := Open(context.Background(), dir); err == nil {
		t.Error("Open accepted a bare repository")
	}
}

func TestCreate(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)

	wt, err := r.Create(ctx, "one")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if wt.BaseBranch != "main" {
		t.Errorf("base branch = %q, want main", wt.BaseBranch)
	}
	if wt.Branch != "github.com/ibro-3/amux/one" {
		t.Errorf("branch = %q, want amux/one", wt.Branch)
	}
	if wt.Path != Path(r.Root, "one") {
		t.Errorf("path = %q, want %q", wt.Path, Path(r.Root, "one"))
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "file.txt")); err != nil {
		t.Errorf("worktree does not contain the repo content: %v", err)
	}
}

func TestCreateDetached(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)

	cmd := exec.Command("git", "checkout", "--detach")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("checkout --detach: %v\n%s", err, out)
	}
	if _, err := r.Create(ctx, "one"); err == nil {
		t.Error("Create succeeded on a detached HEAD")
	}
}

func TestCreateUnborn(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	r := openRepo(t, dir)
	if _, err := r.Create(ctx, "one"); err == nil {
		t.Error("Create succeeded in a repository with no commits")
	}
}

func TestCreateExisting(t *testing.T) {
	ctx := context.Background()
	r := openRepo(t, initRepo(t))

	if _, err := r.Create(ctx, "one"); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if _, err := r.Create(ctx, "one"); err == nil {
		t.Error("second Create with the same name succeeded")
	}
}

func TestCreateStaleBranch(t *testing.T) {
	ctx := context.Background()
	root := initRepo(t)
	r := openRepo(t, root)

	cmd := exec.Command("git", "branch", "github.com/ibro-3/amux/two")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v\n%s", err, out)
	}
	if _, err := r.Create(ctx, "two"); err == nil {
		t.Error("Create succeeded despite an existing branch")
	}
}

func TestCreateAfterStaleRegistration(t *testing.T) {
	ctx := context.Background()
	r := openRepo(t, initRepo(t))

	wt, err := r.Create(ctx, "one")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Simulate a hand-deleted worktree directory.
	if err := os.RemoveAll(wt.Path); err != nil {
		t.Fatal(err)
	}
	// The branch still exists, so this must fail with a clear branch error...
	if _, err := r.Create(ctx, "one"); err == nil {
		t.Fatal("Create succeeded with a stale branch present")
	}
	// ...but the stale registration must have been pruned on the way.
	cmd := exec.Command("git", "worktree", "list", "--porcelain")
	cmd.Dir = r.Root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), wt.Path) {
		t.Error("stale worktree registration was not pruned")
	}
}
