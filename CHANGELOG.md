# Changelog

All notable changes to this project are documented here.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-19

First public release: an agent-aware terminal multiplexer where a daemon owns
AI-agent sessions and a TUI shows their status at a glance.

### Added

- **Daemon-owned sessions**: agents run in PTYs behind one unix socket, so
  sessions survive client detach. Framed, versioned protocol with HELLO
  negotiation, per-subscription flow-control windows and cumulative ACKs.
- **Passthrough attach**: byte-exact terminal handoff with log-backed replay
  (no gaps or duplicates across the replay/live boundary), a prefix scanner
  with bracketed-paste tracking, and full terminal mode save/restore on
  detach, signals and panics.
- **TUI**: attention-sorted session sidebar with status badges, type-to-filter,
  live rendered preview, attach handoff, fan-out modal, and close
  confirmation. Adaptive layout with a 40x10 minimum, status legend in help,
  and color used only where the terminal supports it.
- **Fan-out**: one prompt to every marked session with per-target templating
  (`{{session}}`, `{{agent}}`, `{{worktree}}`) and a per-target result report.
- **Worktrees**: one git worktree per session (`<repo>.worktrees/<name>` on
  `amux/<name>`), rolled back on spawn failure, with a safe close flow:
  merge (WIP commit, base verification, conflict abort), keep, or remove
  after an explicit listing of untracked and ignored files.
- **Waiting detection**: rendered-screen heuristics with confidence levels
  and hysteresis; terminal transitions are never delayed.
- **Restore**: sessions come back after a daemon restart under their original
  names and worktrees, with per-agent resume arguments where configured.
- **CLI**: `new`, `ls [--json]`, `send`, `attach`, `close`, `restore`,
  `orphans`, `daemon start|stop|status|restart`, `hook` stub. Flags and
  positional arguments can be interleaved.
- **Config**: optional TOML at `~/.config/amux/config.toml` with validated
  defaults for agents, keys and retention.
- **Logging**: per-session raw PTY segments, an index, a shared event log and
  retention by session count and bytes.
- **CI**: GitHub Actions macOS workflow plus PTY smoke tests.

### Known limitations

See [docs/known-limitations.md](docs/known-limitations.md): escaped
descendants, log holes on slow disks, replayed terminal queries, macOS
durability details, client-side fan-out queueing, partial detection patterns,
and no restart binding in the TUI yet.

[Unreleased]: https://github.com/ibro-3/amux/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/ibro-3/amux/releases/tag/v0.1.0
