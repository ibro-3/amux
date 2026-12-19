package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/ibro-3/amux/internal/attach"
	"github.com/ibro-3/amux/internal/client"
	"github.com/ibro-3/amux/internal/config"
	"github.com/ibro-3/amux/internal/daemon"
	"github.com/ibro-3/amux/internal/tui"
	"github.com/ibro-3/amux/internal/version"
	"github.com/ibro-3/amux/internal/worktree"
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

	// A SIGTERM from systemd/logout closes the daemon cleanly; live sessions
	// follow the stop policy (Close kills them, like stop --force).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		srv.Close()
	}()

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
	logPath := filepath.Join(logDir, "daemon.log")
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 10<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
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
	fmt.Fprintf(stderr, "amux: daemon did not become ready; see %s\n", logPath)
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
	if err := parseArgs(fs, args); err != nil {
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

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	sessionName := *name
	if sessionName == "" {
		sessionName = autoSessionName(c, agentName)
	}

	ctx := context.Background()
	params := map[string]any{
		"agent":  agentName,
		"name":   sessionName,
		"dir":    abs,
		"prompt": *prompt,
	}
	if !*noWorktree {
		repo, err := worktree.Open(ctx, abs)
		if err != nil {
			fmt.Fprintf(stderr, "amux: %v\namux: pass --no-worktree to run without one\n", err)
			return 1
		}
		wt, err := repo.Create(ctx, sessionName)
		if err != nil {
			fmt.Fprintf(stderr, "amux: %v\n", err)
			return 1
		}
		params["dir"] = wt.Path
		params["repo_root"] = wt.Root
		params["worktree"] = wt.Path
		params["branch"] = wt.Branch
		params["base_branch"] = wt.BaseBranch
		params["base_commit"] = wt.BaseCommit
	}

	var info daemon.SessionInfo
	if err := c.Request("session.new", params, &info); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		if wtPath, ok := params["worktree"].(string); ok {
			fmt.Fprintf(stderr, "amux: the worktree at %s was kept\n", wtPath)
		}
		return 1
	}
	fmt.Fprintln(stdout, info.Name)

	if *attach {
		return runAttach([]string{info.Name}, stdout, stderr)
	}
	return 0
}

// autoSessionName picks <agent>-<n>, the first free number.
func autoSessionName(c *client.Client, agentName string) string {
	var list []daemon.SessionInfo
	if err := c.Request("session.list", nil, &list); err != nil {
		return agentName + "-1"
	}
	for i := 1; ; i++ {
		candidate := fmt.Sprintf("%s-%d", agentName, i)
		taken := false
		for _, s := range list {
			if s.Name == candidate {
				taken = true
				break
			}
		}
		if !taken {
			return candidate
		}
	}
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
	if err := parseArgs(fs, args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "amux close: exactly one session is required")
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

	// Read the record before killing: the kill removes it.
	store := daemon.NewStore(config.DefaultStateDir())
	meta, metaErr := store.Load(name)

	// The agent must be stopped before worktree operations.
	if err := c.Request("session.kill", map[string]any{"name": name}, nil); err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	if metaErr != nil || meta.Worktree == "" {
		fmt.Fprintln(stdout, name)
		return 0
	}

	var action worktree.Action
	switch {
	case *merge:
		action = worktree.ActionMerge
	case *keep:
		action = worktree.ActionKeep
	case *remove:
		action = worktree.ActionRemove
	}
	if action == "" {
		if !isInteractive() {
			fmt.Fprintln(stderr, "amux close: choose --merge, --keep or --remove (no tty for a prompt)")
			return 2
		}
		fmt.Fprintf(stderr, "merge, keep or remove worktree %s? [m/k/r] ", meta.Worktree)
		action = readAction()
		if action == "" {
			fmt.Fprintln(stderr, "amux close: no action chosen")
			return 2
		}
	}

	wt := worktree.Worktree{
		Name:       meta.Name,
		Root:       meta.RepoRoot,
		Path:       meta.Worktree,
		Branch:     meta.Branch,
		BaseBranch: meta.BaseBranch,
		BaseCommit: meta.BaseCommit,
	}
	ctx := context.Background()
	res, err := worktree.Close(ctx, wt, worktree.CloseOptions{Action: action, Confirmed: *yes})
	if err != nil && errors.Is(err, worktree.ErrNeedsConfirmation) && !*yes && isInteractive() {
		fmt.Fprintln(stderr, err)
		fmt.Fprint(stderr, "proceed anyway? [y/N] ")
		if strings.EqualFold(readLine(), "y") {
			res, err = worktree.Close(ctx, wt, worktree.CloseOptions{Action: action, Confirmed: true})
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	for _, commit := range res.DestroyedCommits {
		fmt.Fprintf(stderr, "amux: destroyed commit: %s\n", commit)
	}
	fmt.Fprintf(stdout, "closed %s (%s)\n", name, action)
	return 0
}

// isInteractive reports whether stdin is a terminal.
func isInteractive() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// readLine reads one line from stdin.
func readLine() string {
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimSpace(line)
}

// readAction maps one prompt answer to a worktree action.
func readAction() worktree.Action {
	switch strings.ToLower(readLine()) {
	case "m", "merge":
		return worktree.ActionMerge
	case "k", "keep":
		return worktree.ActionKeep
	case "r", "remove":
		return worktree.ActionRemove
	}
	return ""
}

func runAttach(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	fs.SetOutput(stderr)
	readOnly := fs.Bool("read-only", false, "attach as a viewer")
	if err := parseArgs(fs, args); err != nil {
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
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool("all", false, "restore every recorded session")
	if err := parseArgs(fs, args); err != nil {
		return 2
	}
	if !*all && fs.NArg() != 1 {
		fmt.Fprintln(stderr, "amux restore: name a session or pass --all")
		return 2
	}
	want := ""
	if fs.NArg() == 1 {
		want = fs.Arg(0)
	}

	store := daemon.NewStore(config.DefaultStateDir())
	metas, problems := store.List()
	for _, p := range problems {
		fmt.Fprintf(stderr, "amux: %s: %v\n", p.Name, p.Err)
	}

	c, err := connect(true)
	if err != nil {
		fmt.Fprintf(stderr, "amux: %v\n", err)
		return 1
	}
	defer c.Close()

	matched := 0
	failed := 0
	for _, m := range metas {
		if want != "" && m.Name != want {
			continue
		}
		matched++

		params := map[string]any{
			"agent":  m.Agent,
			"name":   m.Name,
			"dir":    m.Dir,
			"resume": true,
		}
		if m.Worktree != "" {
			params["dir"] = m.Worktree
			params["repo_root"] = m.RepoRoot
			params["worktree"] = m.Worktree
			params["branch"] = m.Branch
			params["base_branch"] = m.BaseBranch
			params["base_commit"] = m.BaseCommit
		}
		if err := c.Request("session.new", params, nil); err != nil {
			fmt.Fprintf(stderr, "amux: restore %s: %v\n", m.Name, err)
			failed++
			continue
		}
		fmt.Fprintln(stdout, "restored "+m.Name)
	}

	if want != "" && matched == 0 {
		fmt.Fprintf(stderr, "amux: no recorded session %q\n", want)
		return 1
	}
	if failed > 0 {
		return 1
	}
	return 0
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
