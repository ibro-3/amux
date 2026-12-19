package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/daemon"
	"github.com/ibro-3/amux/internal/worktree"
)

// isolate points amux at temp state and runtime dirs.
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("AMUX_STATE_DIR", tempDir(t))
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir(t))
}

// runtimeDir is a short temp dir for the daemon socket: t.TempDir embeds the
// test name, which can push a unix socket path past its length limit on macOS.
func runtimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "amux-rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// tempDir is t.TempDir plus an explicit RemoveAll cleanup that runs before
// the automatic one, so files the daemon leaves behind never fail cleanup.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startTestDaemon(t *testing.T) *daemon.Server {
	t.Helper()
	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{"cat": {Command: "cat"}}

	srv := daemon.New(cfg, config.DefaultStateDir(), "test")
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	return srv
}

func runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = Run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestLsEmpty(t *testing.T) {
	isolate(t)

	code, out, _ := runCLI(t, "ls")
	if code != 0 || !strings.Contains(out, "no sessions") {
		t.Fatalf("code = %d, out = %q", code, out)
	}
}

func TestLsJSONFromState(t *testing.T) {
	isolate(t)
	store := daemon.NewStore(config.DefaultStateDir())
	if err := store.Save(daemon.Meta{Name: "one", Agent: "cat", Status: daemon.StatusWorking, PID: 42}); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCLI(t, "ls", "--json")
	if code != 0 {
		t.Fatalf("code = %d", code)
	}
	var rows []sessionRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("json: %v (%q)", err, out)
	}
	if len(rows) != 1 || rows[0].Name != "one" || rows[0].Agent != "cat" || rows[0].Status != daemon.StatusWorking {
		t.Fatalf("rows = %+v", rows)
	}
	if !rows[0].Stale {
		t.Error("status should be stale without a daemon")
	}
}

func TestDaemonStatusNotRunning(t *testing.T) {
	isolate(t)

	code, out, _ := runCLI(t, "daemon", "status")
	if code != 0 || !strings.Contains(out, "not running") {
		t.Fatalf("code = %d, out = %q", code, out)
	}
}

func TestNewSendClose(t *testing.T) {
	isolate(t)
	startTestDaemon(t)

	code, out, stderr := runCLI(t, "new", "--name", "one", "--no-worktree", "--cwd", tempDir(t), "cat")
	if code != 0 {
		t.Fatalf("new: code = %d, stderr = %q", code, stderr)
	}
	if strings.TrimSpace(out) != "one" {
		t.Fatalf("new output = %q, want the session name", out)
	}

	if code, _, stderr := runCLI(t, "send", "on", "hello"); code != 0 {
		t.Fatalf("send by prefix: code = %d, stderr = %q", code, stderr)
	}

	if code, _, stderr := runCLI(t, "close", "one"); code != 0 {
		t.Fatalf("close: code = %d, stderr = %q", code, stderr)
	}

	code, out, _ = runCLI(t, "ls")
	if code != 0 || !strings.Contains(out, "no sessions") {
		t.Fatalf("ls after close: code = %d, out = %q", code, out)
	}
}

func TestSendUnknownSession(t *testing.T) {
	isolate(t)
	startTestDaemon(t)

	if code, _, _ := runCLI(t, "send", "nope", "hi"); code == 0 {
		t.Error("send to an unknown session succeeded")
	}
}

func TestDaemonStopRefusesThenForce(t *testing.T) {
	isolate(t)
	srv := startTestDaemon(t)

	if code, _, stderr := runCLI(t, "new", "--name", "one", "--no-worktree", "--cwd", tempDir(t), "cat"); code != 0 {
		t.Fatalf("new: %s", stderr)
	}

	if code, _, _ := runCLI(t, "daemon", "stop"); code == 0 {
		t.Fatal("stop with live sessions succeeded")
	}

	if code, _, stderr := runCLI(t, "daemon", "stop", "--force"); code != 0 {
		t.Fatalf("stop --force: code = %d, stderr = %q", code, stderr)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.Dial("unix", srv.SocketPath())
		if err != nil {
			return
		}
		conn.Close()
		if time.Now().After(deadline) {
			t.Fatal("daemon still listening after stop --force")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// initRepo creates a temp git repo with one commit.
func initRepo(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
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
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir
}

func TestNewInRepoCreatesWorktree(t *testing.T) {
	isolate(t)
	startTestDaemon(t)
	repoDir := initRepo(t)

	code, out, stderr := runCLI(t, "new", "--name", "one", "--cwd", repoDir, "cat")
	if code != 0 {
		t.Fatalf("new: code = %d, stderr = %q", code, stderr)
	}
	if strings.TrimSpace(out) != "one" {
		t.Fatalf("new output = %q", out)
	}

	wtPath := worktree.Path(repoDir, "one")
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("worktree not created: %v", err)
	}

	if code, _, stderr := runCLI(t, "close", "--keep", "one"); code != 0 {
		t.Fatalf("close --keep: code = %d, stderr = %q", code, stderr)
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatal("keep removed the worktree")
	}
}
