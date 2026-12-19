package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/daemon"
)

// waitFileContains polls path until it contains want, failing the test after a
// deadline.
func waitFileContains(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ := os.ReadFile(path)
	t.Fatalf("%s never contained %q (has %q)", path, want, data)
}

// TestRestoreAfterDaemonRestart walks the release checkpoint: a session is
// created, the daemon dies, a new daemon reconciles the persisted state, and
// `amux restore` respawns the session under its original name with the
// agent's resume arguments.
func TestRestoreAfterDaemonRestart(t *testing.T) {
	isolate(t)

	// A fake agent records its argv on every spawn, then stays alive on the
	// PTY so the session looks like a real interactive agent.
	logPath := filepath.Join(tempDir(t), "argv.log")
	script := filepath.Join(tempDir(t), "agent.sh")
	body := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + logPath + "\nexec cat\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{
		"fake": {Command: script, ResumeArgs: []string{"--resume"}},
	}
	start := func() *daemon.Server {
		srv := daemon.New(cfg, config.DefaultStateDir(), "test")
		if err := srv.Listen(); err != nil {
			t.Fatalf("Listen: %v", err)
		}
		go srv.Serve()
		return srv
	}

	first := start()
	if code, _, stderr := runCLI(t, "new", "fake", "--name", "one", "--no-worktree"); code != 0 {
		t.Fatalf("new: code %d: %s", code, stderr)
	}
	waitFileContains(t, logPath, "\n") // first spawn logged (empty argv line)

	// The restart: stop the daemon (sessions are killed, state persists),
	// then bring a fresh daemon up on the same state dir and reconcile.
	if err := first.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	second := start()
	t.Cleanup(func() { second.Close() })
	second.ReconcileState()

	code, out, stderr := runCLI(t, "restore", "one")
	if code != 0 {
		t.Fatalf("restore: code %d, out %q, stderr %q", code, out, stderr)
	}
	if !strings.Contains(out, "restored one") {
		t.Fatalf("restore output = %q", out)
	}

	// The agent was respawned with its resume arguments.
	waitFileContains(t, logPath, "--resume")

	// Exactly one session exists, under the original name.
	code, out, _ = runCLI(t, "ls", "--json")
	if code != 0 {
		t.Fatalf("ls: code %d", code)
	}
	var rows []sessionRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("ls json: %v (%q)", err, out)
	}
	count := 0
	for _, r := range rows {
		if r.Name == "one" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("session one appears %d times, want 1: %+v", count, rows)
	}
}
