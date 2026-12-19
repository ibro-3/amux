//go:build linux || darwin

package attach

import (
	"bytes"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/ibro-3/amux/internal/client"
	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/daemon"
)

func TestPrefixScanner(t *testing.T) {
	const p = 0x01
	cases := []struct {
		name  string
		feeds [][]byte
		want  []prefixEvent
	}{
		{
			name:  "plain text forwards",
			feeds: [][]byte{[]byte("hello")},
			want:  []prefixEvent{{actionForward, []byte("hello")}},
		},
		{
			name:  "prefix prefix sends literal",
			feeds: [][]byte{{p, p}},
			want:  []prefixEvent{{actionForward, []byte{p}}},
		},
		{
			name:  "prefix d detaches",
			feeds: [][]byte{{p, 'd'}},
			want:  []prefixEvent{{actionDetach, nil}},
		},
		{
			name:  "unbound binding is replayed",
			feeds: [][]byte{{p, 'x'}},
			want:  []prefixEvent{{actionForward, []byte{p, 'x'}}},
		},
		{
			name:  "split prefix across feeds",
			feeds: [][]byte{{p}, {'d'}},
			want:  []prefixEvent{{actionDetach, nil}},
		},
		{
			name:  "prefix inside paste is data",
			feeds: [][]byte{[]byte("\x1b[200~"), {p, 'd'}, []byte("\x1b[201~")},
			want: []prefixEvent{
				{actionForward, []byte("\x1b[200~")},
				{actionForward, []byte{p, 'd'}},
				{actionForward, []byte("\x1b[201~")},
			},
		},
		{
			name:  "paste marker split across feeds",
			feeds: [][]byte{[]byte("\x1b[20"), []byte("0~"), []byte("x"), []byte("\x1b[201~")},
			want: []prefixEvent{
				{actionForward, []byte("\x1b[200~")},
				{actionForward, []byte("x")},
				{actionForward, []byte("\x1b[201~")},
			},
		},
		{
			name:  "other escape sequences forward",
			feeds: [][]byte{[]byte("\x1b[A")},
			want:  []prefixEvent{{actionForward, []byte("\x1b[A")}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newPrefixScanner(p)
			var got []prefixEvent
			for _, feed := range tc.feeds {
				got = append(got, s.Feed(feed)...)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("events = %+v, want %+v", got, tc.want)
			}
			for i := range got {
				if got[i].action != tc.want[i].action || !bytes.Equal(got[i].data, tc.want[i].data) {
					t.Errorf("event %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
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

func TestAttachPassthrough(t *testing.T) {
	t.Setenv("AMUX_STATE_DIR", tempDir(t))
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir(t))

	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{"cat": {Command: "cat"}}
	srv := daemon.New(cfg, config.DefaultStateDir(), "test")
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })

	c, err := client.Dial(config.DefaultStateDir())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if err := c.Request("session.new", map[string]any{"agent": "cat", "name": "one", "dir": tempDir(t)}, nil); err != nil {
		t.Fatalf("session.new: %v", err)
	}
	c.Close()

	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("pty.Open: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	if err := pty.Setsize(slave, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatalf("Setsize: %v", err)
	}

	c2, err := client.Dial(config.DefaultStateDir())
	if err != nil {
		t.Fatalf("dial attach: %v", err)
	}
	defer c2.Close()

	done := make(chan error, 1)
	go func() {
		done <- Attach(c2, "one", Options{In: slave, Out: slave, TTY: slave, Prefix: 0x01})
	}()

	var mu sync.Mutex
	var got strings.Builder
	updated := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				mu.Lock()
				got.Write(buf[:n])
				mu.Unlock()
				select {
				case updated <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitFor := func(want string) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			mu.Lock()
			seen := got.String()
			mu.Unlock()
			if strings.Contains(seen, want) {
				return
			}
			select {
			case <-updated:
			case <-timeout:
				t.Fatalf("timed out waiting for %q, got %q", want, seen)
			}
		}
	}

	if _, err := master.Write([]byte("hello\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	waitFor("hello")

	if _, err := master.Write([]byte{0x01, 'd'}); err != nil {
		t.Fatalf("write detach: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Attach: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("attach did not return after detach")
	}

	after, err := getTermios(slave.Fd())
	if err != nil {
		t.Fatalf("getTermios: %v", err)
	}
	if after.Lflag&syscall.ECHO == 0 {
		t.Error("terminal not restored: ECHO still off")
	}
}
