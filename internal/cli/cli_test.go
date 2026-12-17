package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"amux/internal/config"
	"amux/internal/daemon"
)

// isolate points amux at temp state and runtime dirs.
func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("AMUX_STATE_DIR", tempDir(t))
	t.Setenv("XDG_RUNTIME_DIR", tempDir(t))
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

	code, out, stderr := runCLI(t, "new", "--name", "one", "--cwd", tempDir(t), "cat")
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

	if code, _, stderr := runCLI(t, "new", "--name", "one", "--cwd", tempDir(t), "cat"); code != 0 {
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
