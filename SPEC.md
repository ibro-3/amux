# Spec: amux — V1

## Objective
amux is a local, agent-aware terminal multiplexer. One daemon owns AI-agent sessions in PTYs; a TUI client shows every session's status at a glance (working / waiting for input / done / crashed), lets you jump into any agent instantly, fan out prompts, and gives each session its own git worktree so parallel agents never collide. Success = the success criteria below, all green.

User story: *As one developer running several coding agents, I open amux, see which agent is blocked on me, answer it, fan a refactor prompt out to three others, and close finished sessions by merging their worktrees safely.*

## Tech Stack
- Go (current stable), module path `amux`
- Approved runtime dependencies: `creack/pty`, `bubbletea`, `lipgloss`, and one terminal emulator (`charm.land/cvt` — decided by the spike; its predecessor `charmbracelet/x/vt` is deprecated)
- Everything else stdlib: `flag`, `slog`, `testing`, `regexp`, `text/template`, `encoding/json`. No cobra, viper or testify.
- Platforms: Linux (development), macOS (GitHub Actions CI)

## Commands
```
Build:   go build ./cmd/amux
Install: go install ./cmd/amux
Test:    go test -race ./...
Vet:     go vet ./...
Format:  gofmt -l -w .
Run:     ./amux            # TUI
         ./amux daemon     # daemon, foreground
CI:      GitHub Actions macOS workflow -> go test -race ./... (includes PTY smoke)
```

## Project Structure
```
cmd/amux/          entry point, subcommand dispatch
internal/protocol/ framed stream, JSON envelopes, version handshake
internal/daemon/   actor loop, session registry, PTY pumps, kill/reap, client queues
internal/tui/      bubbletea app, sidebar + filter, preview, attach handoff
internal/agent/    built-in agent definitions, heuristic patterns
internal/config/   TOML schema, defaults, validation
internal/worktree/ git worktree create / close / merge / remove flows
internal/logging/  raw log, index, events JSONL, retention
internal/emulator/ terminal screen model shared by preview and detection
SPEC.md            this spec
```

## Code Style
gofmt-formatted, standard Go. Example of the expected shape:

```go
// internal/worktree/create.go
func Create(ctx context.Context, repo, name string) (Worktree, error) {
	path, branch := worktreePath(repo, name), branchPrefix+name
	if err := git(ctx, repo, "worktree", "add", "-b", branch, path, "HEAD"); err != nil {
		return Worktree{}, fmt.Errorf("create worktree %q: %w", name, err)
	}
	return Worktree{Path: path, Branch: branch}, nil
}
```

Conventions: errors wrapped with `%w` and context; `context.Context` first argument for I/O; no `utils` package; interfaces declared at the consumer; only `cmd/` is public.

## Testing Strategy
- stdlib `testing`, table-driven; `go test -race ./...` mandatory
- Unit: status transition table, waiting heuristics, protocol codec (with `go fuzz`), config parsing, name allocation, template rendering
- Integration: a fake agent script driven against the real daemon over the real socket (spawn/kill escalation, attach writer/viewer handoff, fan-out, slow-client resync, corrupt-state `--recover`, restore, `daemon restart --force`)
- Worktree tests in temp git repos: merge success, conflict, dirty base, base checked out elsewhere, untracked/ignored files at removal, remove with WIP commit
- PTY smoke test: Linux locally, macOS in CI
- No coverage-percentage gate

## Boundaries
- **Always:** gofmt; `go test -race` before commits; state dirs 0700 and files 0600; validate untrusted input at protocol boundaries; verify process identity before signaling
- **Ask first:** adding a dependency; deleting a worktree or branch; changing the socket/protocol or config schema; adding CI
- **Never:** commit secrets or tokens; force-push base branches; discard agent work silently; kill a process group whose identity is unverified; write state non-atomically

## Success Criteria
V1 ships when all hold:
1. The daemon runs and the TUI manages 5 concurrent agent sessions with live status badges.
2. Waiting-for-input is detected at medium+ confidence on the four target agent TUIs (validated in the spike), with no false `waiting` during long tool calls in the recorded corpus.
3. Attach is byte-exact passthrough with replay; prefix controls (switch, detach, fan-out, kill/close, restart, filter, help, mark) work; viewers are read-only.
4. Fan-out with templating sends to marked sessions after confirmation, with a per-target report.
5. Every session has a worktree; close offers merge/keep/remove; merge never discards uncommitted or ignored work; remove requires explicit confirmation.
6. Sessions are restored after daemon restart/reboot (resume where configured, fresh spawn otherwise).
7. `go test -race ./...` is green on Linux.
8. The macOS CI workflow is green (build + PTY smoke).

## Out of Scope (Deferred)
- **v0.2:** native hook adapters (authenticated `amux hook`; Claude Code first, all four capability permitting) and auto-restart with capped backoff
- Tags/groups, web UI, Windows, remote access, multi-user, agent JSON output parsing, headless structured runs
- Documented known limitations rather than V1 requirements: setsid-escaped descendant processes, log holes on slow disks, replayed terminal-query responses, macOS durability via `F_FULLFSYNC`

## Open Questions
- Emulator choice (`charmbracelet/x/vt` vs `vt10x`) — decided by the spike's conformance corpus against a pass/fail threshold
- Exact prompt/working patterns per agent — spike output
- `attach_replay` default cap and the log-queue bound sizes — tuned after the spike
- Module path is `amux` locally; revisit if the project is ever published
