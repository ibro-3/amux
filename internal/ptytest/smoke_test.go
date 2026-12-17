// Package ptytest holds a cross-platform PTY smoke test used by CI.
package ptytest

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/creack/pty"
)

// TestPTYSmoke proves the PTY plumbing works on this platform: spawn,
// resize, read, and reap.
func TestPTYSmoke(t *testing.T) {
	cmd := exec.Command("sh", "-c", "printf 'ok'; sleep 0.1")
	ptmx, err := pty.Start(cmd)
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() {
		ptmx.Close()
		cmd.Wait()
	}()

	if err := pty.Setsize(ptmx, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatalf("Setsize: %v", err)
	}

	buf := make([]byte, 64)
	n, err := ptmx.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if n == 0 {
		t.Fatal("no output from the PTY")
	}
	if got := strings.TrimSpace(string(buf[:n])); got != "ok" {
		t.Errorf("output = %q, want ok", got)
	}
}
