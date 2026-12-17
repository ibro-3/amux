package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"amux/internal/attach"
	"amux/internal/client"
	"amux/internal/config"
	"amux/internal/daemon"
	"amux/internal/tui"
	"amux/internal/version"
)

// daemonInfo mirrors the daemon.info response.
type daemonInfo struct {
	PID      int    `json:"pid"`
	Version  string `json:"version"`
	Sessions int    `json:"sessions"`
}

func runTUI(stdout, stderr io.Writer) int {
	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	m := tui.New(tui.Options{Client: c, StateDir: config.DefaultStateDir()})
	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	return 0
}

// daemonAlive reports whether a daemon answers on the socket.
func daemonAlive() bool {
	c, err := client.Dial(config.DefaultStateDir())
	if err != nil {
		return false
	}
	defer c.Close()
	var info daemonInfo
	return c.Request("daemon.info", nil, &info) == nil
}

// connect dials the daemon, starting one first when start is true.
func connect(start bool) (*client.Client, error) {
	c, err := client.Dial(config.DefaultStateDir())
	if err == nil {
		return c, nil
	}
	if !start {
		return nil, err
	}
	if code := daemonStart(io.Discard, io.Discard); code != 0 {
		return nil, errors.New("cli: could not start the daemon")
	}
	return client.Dial(config.DefaultStateDir())
}

func runDaemon(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return daemonForeground(stdout, stderr)
	}
	switch args[0] {
	case "start":
		return daemonStart(stdout, stderr)
	case "stop":
		return daemonStop(args[1:], stdout, stderr)
	case "status":
		return daemonStatus(stdout, stderr)
	case "restart":
		return daemonRestart(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "amux daemon: unknown subcommand %q\n", args[0])
		return 2
	}
}

// daemonForeground runs the daemon in this process.
func daemonForeground(stdout, stderr io.Writer) int {
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintln(stderr, w)
	}

	srv := daemon.New(cfg, config.DefaultStateDir(), version.String())
	if err := srv.Listen(); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	problems, orphans := srv.ReconcileState()
	for _, p := range problems {
		fmt.Fprintf(stderr, "amux: state %s: %v\n", p.Name, p.Err)
	}
	if len(orphans) > 0 {
		fmt.Fprintf(stderr, "amux: %d orphaned session processes (run amux orphans)\n", len(orphans))
	}
	fmt.Fprintf(stderr, "amux daemon: listening on %s\n", srv.SocketPath())

	if err := srv.Serve(); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	return 0
}

// daemonStart spawns a detached daemon and waits for it to answer.
func daemonStart(stdout, stderr io.Writer) int {
	if daemonAlive() {
		fmt.Fprintln(stdout, "amux daemon: already running")
		return 0
	}

	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	logDir := filepath.Join(config.DefaultStateDir(), "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	logFile, err := os.OpenFile(filepath.Join(logDir, "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer logFile.Close()

	cmd := exec.Command(self, "daemon")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "amux: start daemon: %v\n", err)
		return 1
	}
	_ = cmd.Process.Release()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if daemonAlive() {
			fmt.Fprintln(stdout, "amux daemon: started")
			return 0
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Fprintf(stderr, "amux: daemon did not become ready; see %s\n", filepath.Join(logDir, "daemon.log"))
	return 1
}

func daemonStatus(stdout, stderr io.Writer) int {
	c, err := client.Dial(config.DefaultStateDir())
	if err != nil {
		fmt.Fprintln(stdout, "amux daemon: not running")
		return 0
	}
	defer c.Close()

	var info daemonInfo
	if err := c.Request("daemon.info", nil, &info); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "amux daemon: running (pid %d, %d sessions, version %s)\n", info.PID, info.Sessions, info.Version)
	return 0
}

func daemonStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "kill live sessions")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	c, err := client.Dial(config.DefaultStateDir())
	if err != nil {
		fmt.Fprintln(stdout, "amux daemon: not running")
		return 0
	}
	defer c.Close()

	if err := c.Request("daemon.stop", map[string]any{"force": *force}, nil); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "amux daemon: stopped")
	return 0
}

func daemonRestart(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("daemon restart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	force := fs.Bool("force", false, "kill live sessions")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var stopArgs []string
	if *force {
		stopArgs = append(stopArgs, "--force")
	}
	if code := daemonStop(stopArgs, stdout, stderr); code != 0 {
		return code
	}
	deadline := time.Now().Add(5 * time.Second)
	for daemonAlive() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	return daemonStart(stdout, stderr)
}

// sessionRow is one `amux ls` entry.
type sessionRow struct {
	Name   string        `json:"name"`
	Agent  string        `json:"agent"`
	Status daemon.Status `json:"status"`
	PID    int           `json:"pid"`
	// Stale marks a non-terminal status no daemon is backing (crash,
	// reboot, or daemon never started).
	Stale bool `json:"stale"`
}

func runLs(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	store := daemon.NewStore(config.DefaultStateDir())
	metas, problems := store.List()
	for _, p := range problems {
		fmt.Fprintf(stderr, "amux: %s: %v\n", p.Name, p.Err)
	}

	alive := daemonAlive()
	rows := make([]sessionRow, 0, len(metas))
	for _, m := range metas {
		rows = append(rows, sessionRow{
			Name:   m.Name,
			Agent:  m.Agent,
			Status: m.Status,
			PID:    m.PID,
			Stale:  !alive && !m.Status.IsTerminal(),
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rows); err != nil {
			fmt.Fprintf(stderr, "amux: %v\n", err)
			return 1
		}
		return 0
	}
	if len(rows) == 0 {
		fmt.Fprintln(stdout, "no sessions")
		return 0
	}
	fmt.Fprintf(stdout, "%-24s %-10s %-10s %s\n", "NAME", "AGENT", "STATUS", "PID")
	for _, r := range rows {
		status := string(r.Status)
		if r.Stale {
			status += "?"
		}
		fmt.Fprintf(stdout, "%-24s %-10s %-10s %d\n", r.Name, r.Agent, status, r.PID)
	}
	return 0
}

func runNew(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "session name")
	prompt := fs.String("prompt", "", "initial prompt")
	cwd := fs.String("cwd", "", "working directory (default: current)")
	noWorktree := fs.Bool("no-worktree", false, "do not create a git worktree")
	attach := fs.Bool("attach", false, "attach after creating")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "amux new: exactly one agent name is required")
		return 2
	}
	agentName := fs.Arg(0)

	dir := *cwd
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "amux: %v\n", err)
			return 1
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
		fmt.Fprintf(stderr, "amux: %s is not a directory\n", abs)
		return 1
	}
	if !*noWorktree {
		// Worktree creation lands with the close flow; until then be
		// explicit rather than silently ignoring the flag.
		if _, err := os.Stat(filepath.Join(abs, ".git")); err == nil {
			fmt.Fprintln(stderr, "amux: note: worktree support is not wired yet; running in the given directory")
		}
	}

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	var info daemon.SessionInfo
	if err := c.Request("session.new", map[string]any{
		"agent":  agentName,
		"name":   *name,
		"dir":    abs,
		"prompt": *prompt,
	}, &info); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, info.Name)

	if *attach {
		return runAttach([]string{info.Name}, stdout, stderr)
	}
	return 0
}

func runSend(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	fs.SetOutput(stderr)
	queue := fs.Bool("queue-if-busy", false, "wait until the agent is waiting for input")
	noEnter := fs.Bool("no-enter", false, "do not append a newline")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(stderr, "amux send: usage: amux send <target> <text>")
		return 2
	}
	target := fs.Arg(0)
	text := strings.Join(fs.Args()[1:], " ")

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	name, err := resolveSession(c, target)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}

	if *queue {
		deadline := time.Now().Add(5 * time.Minute)
		for {
			var list []daemon.SessionInfo
			if err := c.Request("session.list", nil, &list); err != nil {
				fmt.Fprintf(stderr, "amux: %v\n", err)
				return 1
			}
			cur := findSession(list, name)
			if cur == nil {
				fmt.Fprintf(stderr, "amux: session %q disappeared\n", name)
				return 1
			}
			if cur.Status == daemon.StatusWaiting {
				break
			}
			if cur.Status.IsTerminal() {
				fmt.Fprintf(stderr, "amux: session %q is %s\n", name, cur.Status)
				return 1
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(stderr, "amux: timed out waiting for %q to need input\n", name)
				return 1
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	data := []byte(text)
	if !*noEnter {
		data = append(data, '\r')
	}
	if err := c.Request("session.input", map[string]any{"name": name, "data": data}, nil); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	return 0
}

func runClose(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("close", flag.ContinueOnError)
	fs.SetOutput(stderr)
	merge := fs.Bool("merge", false, "merge the session worktree into its base branch")
	keep := fs.Bool("keep", false, "keep the session worktree")
	remove := fs.Bool("remove", false, "remove the session worktree")
	yes := fs.Bool("yes", false, "do not prompt")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "amux close: exactly one session is required")
		return 2
	}
	_, _, _ = *merge, *keep, *remove
	_ = *yes
	if *merge || *keep || *remove {
		fmt.Fprintln(stderr, "amux close: worktree actions are not wired yet")
		return 1
	}

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	name, err := resolveSession(c, fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	if err := c.Request("session.kill", map[string]any{"name": name}, nil); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, name)
	return 0
}

func runAttach(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(stderr)
	readOnly := fs.Bool("read-only", false, "attach as a viewer")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "amux attach: exactly one session is required")
		return 2
	}

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	name, err := resolveSession(c, fs.Arg(0))
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}

	prefix := byte(0x01)
	if cfg, err := config.Load(config.DefaultPath()); err == nil {
		if p, err := config.ParsePrefix(cfg.Defaults.Prefix); err == nil {
			prefix = p
		}
	}

	if err := attach.Attach(c, name, attach.Options{
		In:       os.Stdin,
		Out:      os.Stdout,
		TTY:      os.Stdin,
		Prefix:   prefix,
		ReadOnly: *readOnly,
	}); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	return 0
}

func runRestore(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "amux: restore is not implemented yet")
	return 1
}

func runHook(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stderr, "amux: hook is not implemented yet")
	return 1
}

func runOrphans(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("orphans", flag.ContinueOnError)
	fs.SetOutput(stderr)
	kill := fs.Bool("kill", false, "terminate the listed processes")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	store := daemon.NewStore(config.DefaultStateDir())
	metas, _ := store.List()

	var pids []int
	for _, m := range metas {
		for _, pid := range daemon.Orphans(m.Name) {
			if pid == m.PID {
				continue // the recorded leader itself is not an orphan
			}
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)

	if len(pids) == 0 {
		fmt.Fprintln(stdout, "no orphaned processes")
		return 0
	}
	for _, pid := range pids {
		fmt.Fprintln(stdout, pid)
	}
	if *kill {
		for _, pid := range pids {
			if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
				fmt.Fprintf(stderr, "amux: kill %d: %v\n", pid, err)
			}
		}
		fmt.Fprintln(stdout, "sent SIGTERM")
	}
	return 0
}

func findSession(list []daemon.SessionInfo, name string) *daemon.SessionInfo {
	for i := range list {
		if list[i].Name == name {
			return &list[i]
		}
	}
	return nil
}

// resolveSession maps a target string to a session name: exact match first,
// then a unique prefix.
func resolveSession(c *client.Client, target string) (string, error) {
	var list []daemon.SessionInfo
	if err := c.Request("session.list", nil, &list); err != nil {
		return "", err
	}

	var prefixes []string
	for _, s := range list {
		if s.Name == target {
			return s.Name, nil
		}
		if strings.HasPrefix(s.Name, target) {
			prefixes = append(prefixes, s.Name)
		}
	}

	switch len(prefixes) {
	case 1:
		return prefixes[0], nil
	case 0:
		return "", fmt.Errorf("no session matches %q", target)
	default:
		sort.Strings(prefixes)
		return "", fmt.Errorf("ambiguous target %q: %s", target, strings.Join(prefixes, ", "))
	}
}
