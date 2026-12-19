# amux

An agent-aware terminal multiplexer: a daemon owns your AI-agent sessions, and a TUI shows every session's status at a glance so you can jump into whichever agent is waiting on you.

- **Statuses, not tabs** - see which of your agents is working, waiting for input, done or crashed.
- **Instant attach** - byte-exact terminal passthrough with replay, so you can leave and come back.
- **Fan-out** - send one prompt to several marked sessions at once, with per-session templating.
- **One worktree per session** - parallel agents never collide, and closing a session merges or discards its work safely.

## Requirements

TTY, UTF-8, and a terminal of at least 40x10 (80x24 recommended). Truecolor, mouse and bracketed paste are used when available. Supported platforms: Linux and macOS.

## Install

```sh
go install github.com/ibro-3/amux/cmd/amux@latest
```

Or from a checkout: `go install ./cmd/amux`.

## Quick start

```sh
amux                                   # open the TUI (starts the daemon if needed)
amux new claude                        # spawn an agent session
amux new opencode --name docs --cwd .   # explicit name and directory
amux ls                                # list sessions
amux send docs "update the README"      # type into a session
amux attach docs                       # attach directly (Ctrl-a d to detach)
amux close docs --merge                # stop it and merge its worktree
```

In the TUI: `j`/`k` move, `enter` attaches, `/` filters, `space` marks, `f` fans out, `x` closes (asks first), `q` quits, `?` shows help.

## Configuration

`~/.config/amux/config.toml` (XDG-respecting; `~/Library/Application Support/amux` on macOS). Every field is optional.

```toml
[defaults]
prefix = "C-a"
retention_sessions = 20
retention_bytes = 524288000
attach_replay = 2097152

[agents.claude]
command = "claude"
prompt_pattern = "❯ "
working_pattern = "esc to interrupt"
bottom_lines = 8

[keys]
detach = "d"
```

State and logs live under `~/.local/state/amux` (Linux) or `~/Library/Application Support/amux/state` (macOS); `AMUX_STATE_DIR` overrides it.

## Statuses

`starting` · `working` · `waiting` · `done` · `crashed` · `exited`

Heuristic detection currently only has the patterns recorded in the spike corpus; agents without patterns stay in `working`/`starting` until you configure them. Native hook adapters are the v0.2 plan.

## Worktrees

`amux new` creates `<repo>.worktrees/<name>` on branch `amux/<name>` from the current HEAD. `amux close` offers `--merge` (auto-commit WIP, merge into the recorded base branch), `--keep` (leave everything) or `--remove` (destroy after an explicit listing). Nothing is ever discarded without a listing.

## Development

```sh
go build ./...
go vet ./...
go test -race ./...
```

The spec is [SPEC.md](SPEC.md), the plan is [tasks/plan.md](tasks/plan.md). Known limitations are in [docs/known-limitations.md](docs/known-limitations.md).
