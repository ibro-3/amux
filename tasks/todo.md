# amux v0.1 - Task List

Plan: [plan.md](./plan.md) · Spec: [../SPEC.md](../SPEC.md)

## Task 1: Repository scaffolding

**Description:** Initialize the Go module `amux`, the directory skeleton from the spec, a `.gitignore`, and `cmd/amux/main.go` with subcommand dispatch (none = TUI, `daemon`, `ls`, `new`, `send`, `attach`, `close`, `restore`, `orphans`, `hook` stub) where every subcommand currently returns a "not implemented" error. Optionally `git init` the repo (pending user preference).

**Acceptance criteria:**
- [ ] `go build ./...` succeeds
- [ ] `go run ./cmd/amux --version` prints a version
- [ ] Unknown subcommand exits non-zero with usage text
- [ ] `internal/` package stubs exist for protocol, daemon, tui, agent, config, worktree, logging, emulator

**Verification:**
- [ ] Build succeeds: `go build ./...`
- [ ] Tests pass: `go test ./...`
- [ ] Manual check: `go run ./cmd/amux foo` prints usage and exits 1

**Dependencies:** None

**Files likely touched:**
- `go.mod`
- `.gitignore`
- `cmd/amux/main.go`
- `internal/version/version.go`

**Estimated scope:** Small (4 files)

---

## Task 2: Agent TUI spike

**Description:** Build a throwaway PTY recorder (`cmd/amux-spike`) that spawns a command in a PTY, logs raw output, and can be resized. Use it to record real screens from Claude Code, OpenCode, Codex and Gemini CLI (list which are installed; note gaps honestly if one is missing). Analyze the recordings: (a) evaluate emulator coverage requirements (alt-screen, truecolor, wide chars, bracketed paste, mouse modes, synchronized output) and choose `charmbracelet/x/vt` or `vt10x` against a written pass/fail threshold; (b) derive `prompt_pattern` / `working_pattern` RE2 regexes per agent, including what a permission dialog and a long tool call look like; (c) save a screen corpus as testdata for detection tests. Findings go to `docs/spike.md`.

**Acceptance criteria:**
- [ ] `docs/spike.md` records the chosen emulator with a justified coverage verdict
- [ ] Per-agent regexes exist for at least the four target agents (or a documented gap for any CLI not installed)
- [ ] A corpus of recorded screens is saved under `internal/agent/testdata/`
- [ ] Long tool calls and permission dialogs are represented in the corpus

**Verification:**
- [ ] Manual check: replay a recorded log through the chosen emulator and compare the rendered screen to the original
- [ ] Build succeeds: `go build ./cmd/amux-spike`

**Dependencies:** Task 1

**Files likely touched:**
- `cmd/amux-spike/main.go`
- `docs/spike.md`
- `internal/agent/testdata/*.txt`

**Estimated scope:** Medium (3 files, many artifacts)

---

## Task 3: Protocol codec, message types, HELLO negotiation

**Description:** Implement the framed stream: 4-byte big-endian length (type + payload), 1-byte type, payload; enforce length >= 1 and <= 1 MiB before allocation; DATA frames carry a subscription id and <= 32 KiB of bytes. Define JSON envelope types (request/response/event with id), HELLO with protocol min/max and build version, ERROR envelope shape, and the pre-agreement state machine (only HELLO allowed, unknown type or second HELLO closes). Write table-driven tests plus a `go fuzz` target for the decoder.

**Acceptance criteria:**
- [ ] Round-trip encode/decode for every frame type
- [ ] Oversized, zero-length and truncated frames are rejected without allocation
- [ ] HELLO mismatch produces a defined error path; version overlap negotiation is tested
- [ ] Fuzz target runs clean for at least one minute

**Verification:**
- [ ] Tests pass: `go test -race ./internal/protocol/`
- [ ] Fuzz: `go test ./internal/protocol/ -fuzz=FuzzDecode -fuzztime=60s`

**Dependencies:** Task 1

**Files likely touched:**
- `internal/protocol/codec.go`
- `internal/protocol/messages.go`
- `internal/protocol/version.go`
- `internal/protocol/codec_test.go`
- `internal/protocol/fuzz_test.go`

**Estimated scope:** Medium (5 files)

---

## Task 4: Config loading

**Description:** TOML loading of `~/.config/amux/config.toml` (XDG-respecting, platform-aware): `[defaults]` (prefix, worktree_dir, retention_sessions, retention_bytes, attach_replay), `[agents.<name>]` (command, args, env, ready_pattern, prompt_pattern, working_pattern, prompt_delay, resume_args, supervised), `[keys]` (named actions). Every field optional with defaults; validation (prefix must be a single control byte other than ESC; agent names valid; unknown keys warn and are ignored; `supervised` warns as v0.2-only).

**Acceptance criteria:**
- [ ] Empty config yields working defaults
- [ ] Each documented key parses and overrides its default
- [ ] Invalid prefix byte and invalid agent name are rejected with clear errors
- [ ] Unknown keys warn once and are ignored

**Verification:**
- [ ] Tests pass: `go test -race ./internal/config/`

**Dependencies:** Task 1

**Files likely touched:**
- `internal/config/config.go`
- `internal/config/defaults.go`
- `internal/config/config_test.go`
- `internal/config/testdata/config.toml`

**Estimated scope:** Medium (4 files)

---

## Task 5: Built-in agent definitions

**Description:** Define the `Agent` type and built-in definitions for `opencode`, `claude`, `codex`, `gemini` (command, default args, env). Patterns come from the Task 2 spike (placeholders until it lands). User config overrides merge field-by-field over the built-ins.

**Acceptance criteria:**
- [ ] `agent.Lookup("claude")` returns a usable definition
- [ ] User TOML overrides individual fields without replacing the whole definition
- [ ] Unknown agent name produces a helpful error listing available names

**Verification:**
- [ ] Tests pass: `go test -race ./internal/agent/`

**Dependencies:** Tasks 1, 2 (patterns)

**Files likely touched:**
- `internal/agent/agent.go`
- `internal/agent/builtin.go`
- `internal/agent/agent_test.go`

**Estimated scope:** Small (3 files)

---

## Task 6: Logging primitives

**Description:** Implement the per-session log set under the state dir (0700 dirs, 0600 files): byte-exact `pty.raw`, `pty.idx` JSONL records ({seq, offset, ts}, resize, log.dropped, resync markers, segment id), and `events.jsonl` with one shared event enum. Writers run off the PTY read path with bounded queues; overflow writes a hole marker; retention prunes only closed, unreferenced sessions (count AND bytes limits).

**Acceptance criteria:**
- [ ] Raw log round-trips byte-exactly in the absence of holes
- [ ] Index records map seq to segment+offset correctly across rotation
- [ ] Retention never prunes an active or replay-pinned session
- [ ] Overflow produces a marker, not corrupt bytes

**Verification:**
- [ ] Tests pass: `go test -race ./internal/logging/`

**Dependencies:** Task 1

**Files likely touched:**
- `internal/logging/log.go`
- `internal/logging/index.go`
- `internal/logging/events.go`
- `internal/logging/retention.go`
- `internal/logging/logging_test.go`

**Estimated scope:** Medium (5 files)

---

## Task 7: Session and PTY core

**Description:** The daemon-side session object: spawn an agent in a new session (`setsid`) via creack/pty, initial 80x24, reader goroutine publishing monotonic seq into the ring (evict only durable bytes), bounded input writer, status transition table with generation-tagged hysteresis timers (terminal transitions never delayed), kill path with start-marker identity verification, TERM -> 5s -> KILL, bounded reap wait, and best-effort orphan scan. Unit and integration tests drive a fake agent script.

**Acceptance criteria:**
- [ ] Spawn/read/write/resize/kill works against the fake agent
- [ ] Terminal transitions are never suppressed by hysteresis
- [ ] Killing a group never signals amux itself (setsid)
- [ ] Identity mismatch refuses to signal
- [ ] `go test -race` passes

**Verification:**
- [ ] Tests pass: `go test -race ./internal/daemon/ -run TestSession`

**Dependencies:** Tasks 3, 6

**Files likely touched:**
- `internal/daemon/session.go`
- `internal/daemon/pty.go`
- `internal/daemon/ring.go`
- `internal/daemon/status.go`
- `internal/daemon/session_test.go`

**Estimated scope:** Large (5 files) - split into two if the estimate proves wrong during implementation.

---

## Task 8: Socket server and client subscriptions

**Description:** The unix socket server: flock singleton, socket dir ownership/permission checks, `socket.path` discovery file, peer-credential validation (SO_PEERCRED / LOCAL_PEERCRED), HELLO gate, request dispatch to the actor, event broadcast, per-subscription queues (control never dropped, data windowed with validated cumulative ACKs, control priority with budget), replay subscription with pinned range and log-backed stitching, and client-disconnect cleanup including writer-role release.

**Acceptance criteria:**
- [ ] Two daemons cannot run on one state dir
- [ ] A client with wrong uid is rejected
- [ ] Slow subscriber cannot block the session reader
- [ ] Replay then live has no gap or duplicate (seq-dedupe)
- [ ] Writer role released on disconnect

**Verification:**
- [ ] Integration tests pass: `go test -race ./internal/daemon/ -run TestServer`

**Dependencies:** Task 7

**Files likely touched:**
- `internal/daemon/server.go`
- `internal/daemon/client.go`
- `internal/daemon/queue.go`
- `internal/daemon/replay.go`
- `internal/daemon/server_test.go`

**Estimated scope:** Large (5 files)

---

## Task 9: State persistence and recovery

**Description:** Per-session `meta.json` (atomic write: tmp + fsync + rename + dir fsync) with schema version and every field restore needs (agent, argv, resume token, cwd, worktree, branch, base, size, env delta). Daemon start reconciles persisted non-terminal statuses against pids using the same identity tuple as kill, clears writer ids, and quarantines one corrupt session without blocking the others. `--recover` scans state and worktree admin dirs to rebuild records; `--discard` and `--discard-worktrees` are defined and confirmed.

**Acceptance criteria:**
- [ ] Crash mid-write never yields unparsable state (rename atomicity test)
- [ ] One corrupt meta.json quarantines only that session
- [ ] Unknown newer schema refuses start with a clear `--recover`/`--discard` message
- [ ] Reconcile never adopts a recycled pid

**Verification:**
- [ ] Tests pass: `go test -race ./internal/daemon/ -run TestState`

**Dependencies:** Task 7

**Files likely touched:**
- `internal/daemon/state.go`
- `internal/daemon/recover.go`
- `internal/daemon/state_test.go`

**Estimated scope:** Medium (3 files)

---

## Task 10: CLI subcommands

**Description:** Implement `amux ls [--json]` (reads state files directly, never auto-starts), `new`, `send`, `close`, `attach`, `restore`, `orphans`, and `daemon start|stop|status|restart` with the auto-start policy (session commands auto-start with a bounded wait; lifecycle and informational commands never do). Target resolution: exact name, else unique prefix, else error.

**Acceptance criteria:**
- [ ] `ls` works with no daemon running and marks stale statuses
- [ ] `daemon status` never starts a daemon; `new` does
- [ ] `daemon stop` refuses with live sessions unless `--force`
- [ ] Ambiguous target prefix errors with candidates

**Verification:**
- [ ] Tests pass: `go test -race ./internal/cli/`
- [ ] Manual check: `go run ./cmd/amux daemon status` prints "not running" without starting one

**Dependencies:** Tasks 8, 9

**Files likely touched:**
- `cmd/amux/main.go`
- `internal/cli/run.go`
- `internal/cli/commands.go`
- `internal/cli/cli_test.go`
- `internal/client/client.go`

**Estimated scope:** Medium (5 files)

---

## Task 11: Attach passthrough with replay and prefix

**Description:** Writer attach: subscribe first, pin replay range, replay from log/ring up to the boundary with resize records and hole handling (reset + resume), then live bytes; ACK replay bytes as consumed, never past the boundary; progress-based stall timer. Terminal raw mode with full mode save/restore (alt-screen, mouse, bracketed paste, kitty keyboard flags, focus reporting, DECCKM, cursor shape, keypad) on detach, SIGTERM, SIGHUP, SIGTSTP and panic. Prefix scanner on raw bytes with bracketed-paste tracking, `Ctrl-a Ctrl-a` literal, unbound key re-sends prefix+key. Explicit SIGWINCH after attach. Viewers get a rendered read-only subscription.

**Acceptance criteria:**
- [ ] Attach to a shell, run vim, detach - terminal is intact
- [ ] Replay of >1 MiB history completes without a forced detach
- [ ] No byte gaps or duplicates across the replay/live boundary (test with a byte-counting fake agent)
- [ ] Pasted text containing the prefix byte does not trigger commands while bracketed paste is on

**Verification:**
- [ ] Tests pass: `go test -race ./internal/attach/ ./internal/daemon/ -run 'TestAttach|TestReplay'`
- [ ] Manual check: attach to `bash`, run `vim`, resize, detach, `stty -a` unchanged

**Dependencies:** Tasks 8, 10

**Files likely touched:**
- `internal/attach/attach.go`
- `internal/attach/prefix.go`
- `internal/attach/terminal.go`
- `internal/attach/attach_test.go`
- `internal/daemon/replay.go` (extend)

**Estimated scope:** Large (5 files)

---

## Task 12: TUI sidebar, filter and preview

**Description:** The bubbletea app: session list sorted by attention (waiting, crashed, working, starting, done, exited), type-to-filter via `/`, status badges with confidence, and a preview pane rendering the selected session's active-buffer grid through the chosen emulator. Unit-test the model update functions (no TUI e2e required by the spec).

**Acceptance criteria:**
- [ ] Sort order follows the attention ranking
- [ ] Filter narrows by name and agent, Esc clears
- [ ] Preview updates from a live fake-agent session
- [ ] Model update functions are unit-tested

**Verification:**
- [ ] Tests pass: `go test -race ./internal/tui/`

**Dependencies:** Task 8

**Files likely touched:**
- `internal/tui/app.go`
- `internal/tui/sidebar.go`
- `internal/tui/preview.go`
- `internal/tui/app_test.go`

**Estimated scope:** Medium (4 files)

---

## Task 13: TUI attach handoff and prefix actions

**Description:** Enter attaches from the TUI by suspending bubbletea and handing the terminal to the passthrough attach from Task 11, returning to the TUI on detach. Prefix actions while attached: n/p switch, d detach, f fan-out modal, k kill/close, r restart, / filter, ? help, space mark. Writer demotion (expiry/steal) returns the client to the sidebar as a viewer with an explicit notice.

**Acceptance criteria:**
- [ ] Attach/detach from the TUI leaves the terminal intact and the sidebar refreshed
- [ ] Every prefix binding is wired and unit-tested at the handler level
- [ ] Demotion shows a notice and drops queued input

**Verification:**
- [ ] Tests pass: `go test -race ./internal/tui/`
- [ ] Manual check: two sessions, switch between them, detach, fan-out one prompt

**Dependencies:** Tasks 11, 12

**Files likely touched:**
- `internal/tui/actions.go`
- `internal/tui/keymap.go`
- `internal/tui/fanout.go`
- `internal/tui/actions_test.go`

**Estimated scope:** Medium (4 files)

---

## Task 14: Worktree creation, naming and validation

**Description:** Create `<repo>.worktrees/<name>` with branch `amux/<name>` from HEAD. Validate names (`^[a-z0-9][a-z0-9-]{0,31}$`, `git check-ref-format`, case-insensitive uniqueness), allocate under the daemon lock against state + branches + worktree dirs (prune stale registrations first), never silently rename `--name`, roll back worktree and branch on spawn failure. Non-repo and bare repo require `--no-worktree`; `--cwd` resolved client-side.

**Acceptance criteria:**
- [ ] Invalid names rejected before touching git
- [ ] Stale branch/worktree conflicts get a suffix for auto names, an error for `--name`
- [ ] Spawn failure leaves no worktree or branch behind
- [ ] `--no-worktree` sessions never create a branch

**Verification:**
- [ ] Tests pass in temp repos: `go test -race ./internal/worktree/ -run TestCreate`

**Dependencies:** Task 9

**Files likely touched:**
- `internal/worktree/worktree.go`
- `internal/worktree/name.go`
- `internal/worktree/worktree_test.go`

**Estimated scope:** Medium (3 files)

---

## Task 15: Close flow - merge, keep, remove

**Description:** The close action: kill and reap the agent first, then act on the chosen option. Merge: stage tracked+untracked (`git add -A`, ignored excluded), commit WIP, verify the base worktree HEAD is the recorded base branch (locate the worktree holding it, else abort), require a clean base, merge with user confirmation, abort on conflict keeping everything. Keep: leave worktree and branch. Remove: diffstat + ignored-file listing + explicit confirmation, then remove and delete the branch (unmerged commits listed first). CLI: `close <name> [--merge|--keep|--remove] [--yes]`; non-TTY requires an action flag.

**Acceptance criteria:**
- [ ] Merge success removes worktree and branch
- [ ] Merge conflict aborts and keeps everything
- [ ] Untracked and ignored files are always listed before any removal
- [ ] A session whose base branch moved cannot be merged into the wrong branch
- [ ] `--yes` never suppresses destruction listings

**Verification:**
- [ ] Tests pass: `go test -race ./internal/worktree/ ./internal/cli/ -run TestClose`

**Dependencies:** Tasks 10, 14

**Files likely touched:**
- `internal/worktree/close.go`
- `internal/worktree/merge.go`
- `internal/worktree/close_test.go`
- `internal/cli/commands.go` (extend)

**Estimated scope:** Medium (4 files)

---

## Task 16: Waiting detection

**Description:** Feed the emulator's rendered active-buffer screen (live stream only, never replay bytes) into the detector: `waiting` = prompt pattern in the bottom region AND no working pattern (quiescence raises confidence, never gates); low confidence never sets `waiting`; medium+ only. Generation-tagged timers, 500ms stability and 1s minimum for heuristic transitions. Adapter interface stub with event expiry semantics (v0.2 fills it). Tests run against the Task 2 corpus.

**Acceptance criteria:**
- [ ] No false `waiting` during long tool calls in the corpus
- [ ] Permission dialogs classify as waiting at medium+
- [ ] A stale timer can never overwrite a terminal status
- [ ] Bottom-region size adapts to rows and is per-agent configurable

**Verification:**
- [ ] Tests pass: `go test -race ./internal/agent/ ./internal/emulator/ -run TestDetect`

**Dependencies:** Tasks 2, 7

**Files likely touched:**
- `internal/agent/detect.go`
- `internal/agent/detect_test.go`
- `internal/emulator/emulator.go`
- `internal/emulator/emulator_test.go`

**Estimated scope:** Medium (4 files)

---

## Task 17: Fan-out

**Description:** Send one prompt to marked sessions: sidebar multi-select, confirmation modal, Go text/template rendering with only `{{.session}}`, `{{.worktree}}`, `{{.agent}}` defined, daemon-side execution with per-target result events (delivered even if the requesting client disconnects, always appended to events.jsonl), `--queue-if-busy` gated on medium+ waiting with a timeout and per-target failure report, and per-target status policy (warn or refuse when the agent is busy).

**Acceptance criteria:**
- [ ] Marked sessions receive the rendered prompt in order
- [ ] Busy targets follow the chosen policy and are reported individually
- [ ] Queue timeout produces a failure report, not a silent drop
- [ ] Template errors are caught before confirmation

**Verification:**
- [ ] Tests pass: `go test -race ./internal/daemon/ ./internal/tui/ -run TestFanout`

**Dependencies:** Tasks 13, 16

**Files likely touched:**
- `internal/daemon/fanout.go`
- `internal/daemon/fanout_test.go`
- `internal/tui/fanout.go` (extend)

**Estimated scope:** Small (3 files)

---

## Task 18: Restore

**Description:** `restore [name] | --all`: respawn agents in their recorded worktrees and branches under their original names, using per-agent `resume_args` where configured and a fresh spawn otherwise. Reconcile stale statuses first, refuse ambiguous states, and never mint a duplicate name.

**Acceptance criteria:**
- [ ] Restored sessions reuse worktree, branch and name exactly
- [ ] Resume args are passed when configured; fresh spawn otherwise
- [ ] Restore after `daemon restart --force` works end-to-end

**Verification:**
- [ ] Tests pass: `go test -race ./internal/daemon/ -run TestRestore`

**Dependencies:** Tasks 9, 14

**Files likely touched:**
- `internal/daemon/restore.go`
- `internal/daemon/restore_test.go`

**Estimated scope:** Small (2 files)

---

## Task 19: Retention and memory caps

**Description:** Enforce the retention policy (closed, unreferenced sessions only; count AND bytes), per-session log cap with rotation honoring replay pins, global daemon memory cap with documented eviction, and background pruning at daemon start and periodically.

**Acceptance criteria:**
- [ ] Active or pinned sessions are never pruned
- [ ] Global memory stays under the cap with 20 sessions and multiple subscribers
- [ ] Rotation never unlinks a segment a replay is reading

**Verification:**
- [ ] Tests pass: `go test -race ./internal/logging/ ./internal/daemon/ -run 'TestRetention|TestLimits'`

**Dependencies:** Tasks 6, 8

**Files likely touched:**
- `internal/logging/retention.go` (extend)
- `internal/daemon/limits.go`
- `internal/daemon/limits_test.go`

**Estimated scope:** Small (3 files)

---

## Task 20: Hardening pass

**Description:** Terminal-mode edge cases from Task 11 verified with real TUIs; stale socket cleanup under lock (ECONNREFUSED -> unlink -> bind); `daemon.log` size-based rotation; daemon SIGTERM handling (refuse/kill per stop policy); viewer liveness timeouts; ACK tombstones after forced detach; idx-before-raw durability ordering; query answering by the emulator only when no writer is attached.

**Acceptance criteria:**
- [ ] Stale socket from a SIGKILLed daemon is recovered automatically
- [ ] `daemon.log` rotates at the configured size
- [ ] A wedged viewer subscription is dropped without affecting others
- [ ] Detached sessions do not hang on DA1/CPR queries

**Verification:**
- [ ] Tests pass: `go test -race ./internal/daemon/ ./internal/attach/`
- [ ] Manual check: kill -9 the daemon, then `amux ls` and `amux daemon start` recover cleanly

**Dependencies:** Tasks 11, 19

**Files likely touched:**
- `internal/daemon/socket.go`
- `internal/daemon/log.go`
- `internal/attach/terminal.go` (extend)
- `internal/daemon/hardening_test.go`

**Estimated scope:** Medium (4 files)

---

## Task 21: CI and PTY smoke tests

**Description:** GitHub Actions workflow for macOS (`macos-latest`): `go build ./...`, `go vet ./...`, `go test -race ./...`. PTY smoke test (spawn, resize, write, read, kill) as build-tagged tests: runs on Linux locally and macOS in CI. GOOS=darwin build check documented for local runs.

**Acceptance criteria:**
- [ ] Workflow file runs on push and PR
- [ ] PTY smoke test passes on Linux locally
- [ ] Workflow is green on macOS

**Verification:**
- [ ] `go test ./internal/ptytest/` passes locally
- [ ] CI run green on the macOS runner (link in the PR)

**Dependencies:** Tasks 11, 20

**Files likely touched:**
- `.github/workflows/macos.yml`
- `internal/ptytest/smoke_linux_test.go`
- `internal/ptytest/smoke_darwin_test.go`

**Estimated scope:** Small (3 files)

---

## Task 22: Documentation

**Description:** README (what amux is, install via `go install ./cmd/amux`, quick start, config reference, keybindings), known limitations (escaped descendants, log holes on slow disks, replayed query responses, macOS durability), and finalize `docs/spike.md`.

**Acceptance criteria:**
- [ ] A new user can install, configure an agent and run the TUI from the README alone
- [ ] Known limitations match the spec's deferred list
- [ ] Config keys documented match Task 4's schema exactly

**Verification:**
- [ ] Manual check: follow the README from a clean shell

**Dependencies:** Tasks 10, 13, 15

**Files likely touched:**
- `README.md`
- `docs/known-limitations.md`
- `docs/spike.md`

**Estimated scope:** Small (3 files)

---

## Task 23: Final verification

**Description:** Run the full gate and audit SPEC success criteria one by one: gofmt clean, `go vet ./...`, `go test -race ./...`, macOS CI green, plus a manual end-to-end session: two real agents, waiting detection, attach, fan-out, worktree close with merge, restore.

**Acceptance criteria:**
- [ ] All 8 SPEC success criteria verified with evidence
- [ ] `gofmt -l .` empty, `go vet ./...` clean, `go test -race ./...` green
- [ ] Manual end-to-end run completed and recorded

**Verification:**
- [ ] `gofmt -l . && go vet ./... && go test -race ./...`

**Dependencies:** Tasks 21, 22

**Files likely touched:** None (verification only)

**Estimated scope:** Small (0 files)

---

## Parallelization notes

- After Task 1: Tasks 3, 4, 6 are independent; Task 2 (spike) runs alongside them.
- After Task 7 (session core): Task 12 (TUI) can run in parallel with Tasks 10, 11 (CLI/attach).
- After Task 9: Task 14 (worktrees) can run in parallel with Tasks 12-13 (TUI).
- Tasks 16, 17, 18, 19, 20 are mostly independent once their dependencies land.
