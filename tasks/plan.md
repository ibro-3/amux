# Implementation Plan: amux v0.1

Source spec: SPEC.md

## Overview

Build amux, an agent-aware terminal multiplexer in Go: a daemon that owns AI-agent sessions in PTYs over a local unix socket, and a bubbletea TUI client with a live status sidebar, byte-exact passthrough attach, prompt fan-out, and one git worktree per session. The build is sliced so the highest-risk work (agent TUI behavior and waiting detection) happens first as a spike, and every later slice delivers something runnable end-to-end.

## Architecture Decisions

- **Daemon owns everything stateful.** PTYs, sessions, logs, worktrees and status live behind one unix socket; the client is thin. Sessions survive client detach by construction.
- **Actor for state, workers for blocking I/O.** Session state is mutated only by a single actor goroutine; git, fsync, PTY writes and file I/O run in workers whose results return via channels.
- **Framed, versioned protocol.** 4-byte big-endian length + 1-byte type + payload, with a HELLO handshake, per-subscription flow-control windows and cumulative ACKs.
- **Replay is log-backed with sequence numbers.** The reader publishes a monotonic seq; the in-memory ring may only evict bytes already durable in the log, so log -> ring -> live stitches without gaps. Attach pins its replay range and ACKs as it consumes.
- **Attach is passthrough; previews are rendered.** The TUI renders vt-grid previews in the sidebar, but Enter attach hands the terminal to the agent byte-exactly (replay first, then live). One writer owns input and winsize; others are read-only viewers.
- **Worktrees are first-class.** A session records its worktree, branch, base branch and base commit; close/merge/remove is the most destructive code path and gets its own test matrix in temp repos.
- **Detection is evidence-based.** A spike records real Claude/Codex/Gemini/OpenCode screens before any pattern is written; heuristics produce confidence, adapters stay v0.2.
- **Stdlib-first.** Only creack/pty, bubbletea, lipgloss and one terminal emulator are dependencies; flag/testing/slog/regexp/text/template cover the rest.

## Task List

### Phase 0: Scaffolding and spike (fail fast on the riskiest unknowns)
- [x] Task 1: Repository scaffolding (go.mod, .gitignore, cmd entry, subcommand dispatch)
- [x] Task 2: Agent TUI spike (capture real screens, choose emulator, derive patterns)

### Checkpoint: Phase 0
- [x] `go build ./...` and `go test ./...` pass on the skeleton
- [x] Emulator choice and per-agent patterns exist in docs/spike.md
- [ ] Human reviews spike findings before detection code is written

### Phase 1: Protocol, config and logging foundations (parallelizable)
- [x] Task 3: Protocol codec, message types, HELLO negotiation
- [x] Task 4: Config loading (TOML, defaults, validation)
- [x] Task 5: Built-in agent definitions
- [x] Task 6: Logging primitives (raw log, index, events, retention)

### Checkpoint: Phase 1
- [x] `go test -race ./internal/...` passes for the four foundation packages
- [x] Fuzz targets for the codec run clean for at least a minute

### Phase 2: Daemon core
- [x] Task 7: Session and PTY core (spawn, ring buffer, kill with identity check, status table)
- [x] Task 8: Socket server and client subscriptions (singleton, queues, hello, events)
- [x] Task 9: State persistence and recovery (per-session meta, reconcile, orphan detection)

### Checkpoint: Phase 2
- [x] Integration test: fake agent spawned, listed, killed, reaped over a real socket
- [x] Corrupt-state recovery test passes

### Phase 3: CLI and raw attach (usable without the TUI)
- [x] Task 10: CLI subcommands (new, ls, send, close, daemon lifecycle, restore, orphans)
- [x] Task 11: Attach passthrough with log-backed replay, prefix scanner, terminal restore

### Checkpoint: Phase 3
- [x] `amux new`, `amux attach`, `amux detach`, `amux ls` work against a real shell session (covered by the in-process PTY integration test)
- [ ] Attaching to a session running vim leaves the terminal intact (needs a manual check by you)

### Phase 4: TUI
- [x] Task 12: Sidebar, filter, status badges, rendered preview pane
- [x] Task 13: Attach handoff and prefix actions (switch, detach, kill, filter, help, mark, fan-out modal)

### Checkpoint: Phase 4
- [ ] Full daily loop works in the TUI with two real agents (needs a manual check by you; restart binding is v0.2)

### Phase 5: Worktrees
- [x] Task 14: Worktree creation, naming, validation, rollback
- [x] Task 15: Close flow (merge / keep / remove, WIP commit, base verification, conflict handling)

### Checkpoint: Phase 5
- [x] Temp-repo test matrix passes (merge, conflict, dirty base, base elsewhere, untracked files, remove)

### Phase 6: Detection and fan-out
- [x] Task 16: Screen-based waiting detection with confidence and hysteresis
- [x] Task 17: Fan-out (selection, templating, confirmation, per-target report, queue-if-busy)

### Checkpoint: Phase 6
- [ ] Corpus test: no false `waiting` during long tool calls; real agent detected medium+
- [ ] Fan-out reaches three sessions with a per-target report

### Phase 7: Restore and hardening
- [x] Task 18: Restore (resume args, worktree reuse, stale status reconciliation)
- [x] Task 19: Retention pruning and memory caps
- [x] Task 20: Terminal-mode hardening, stale socket handling, daemon log rotation (query answering, log rotation and viewer liveness done; real-TUI mode checks are manual)

### Checkpoint: Phase 7
- [x] Daemon restart --force then restore brings sessions back with resume where configured (automated: `internal/cli` `TestRestoreAfterDaemonRestart`)

### Phase 8: CI, docs and final verification
- [x] Task 21: GitHub Actions macOS workflow plus PTY smoke tests
- [x] Task 22: README and known-limitations docs
- [ ] Task 23: Final verification against SPEC success criteria (automated gate green; manual items listed in the report)

### Checkpoint: Complete
- [x] `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green on Linux
- [x] macOS workflow green (run 50468949327)
- [ ] All SPEC success criteria audited and met - audited: criteria 5, 6, 7, 8 have evidence; 2 and 3 are partially met and documented (partial detection corpus; attach prefix has detach only, restart is v0.2); 1 and 4 need a live manual run
- [ ] Ready for review

## Risks and Mitigations

| Risk | Impact | Mitigation |
|------|--------|------------|
| Waiting detection misfires on real agent TUIs | High | Spike first (Task 2); medium+ required to show `waiting`; adapters deferred to v0.2; confidence surfaced in the UI |
| Terminal emulator coverage insufficient (alt-screen, truecolor, kitty keyboard) | High | Spike conformance corpus with pass/fail threshold; documented degradation to raw text tail |
| Passthrough attach corrupts terminal state | Medium | Byte-exact forwarding, mode save/restore, explicit SIGWINCH, tests against vim/less/bash |
| Worktree close destroys unmerged work | High | Auto-commit WIP, confirmations listing untracked/ignored files, conflict abort keeps everything, temp-repo test matrix |
| Concurrency bugs in daemon (races, deadlocks) | Medium | Actor model, worker isolation, `go test -race` mandatory |
| Kill signals the wrong process | Medium | setsid spawn, start-marker verification immediately before signaling, refuse on mismatch |
| Replay gaps/duplicates | Medium | Seq-stitched log -> ring -> live, pinned replay range, ACKs as consumed |
| Scope creep into v0.2 features | Medium | SPEC Out of Scope is enforced; new ideas go to the deferred list |
| macOS-specific behavior untested | Medium | GitHub Actions macOS runner runs the full test suite incl. PTY smoke |

## Open Questions

- Emulator choice (`charmbracelet/x/vt` vs `vt10x`) - resolved by Task 2.
- Exact prompt/working patterns per agent - resolved by Task 2.
- `attach_replay` default cap and log-queue bounds - tuned after Task 2.
- Whether this repo gets `git init` - included as an optional step in Task 1 pending user preference.
