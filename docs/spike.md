# Spike: agent TUIs, emulator coverage, waiting patterns

Part of Task 2. Date: 2026-12-17. Platform: Linux, Go 1.27.5.

## Method

- Recorder: `cmd/amux-spike` spawns a command in a PTY (120x40, `TERM=xterm-256color`), captures raw output for a fixed duration, then hard-kills it so the TUI cannot emit its restore sequences and erase the screen under analysis.
- Each capture is rendered through both emulator candidates and the visible grids are diffed.
- Installed agents: `claude` 2.1.346, `opencode`, `codex`. **Gemini CLI is not installed** on this machine.

## Emulator decision

Candidates: `charmbracelet/x/vt` v0.1.2 (deprecated - its own notice points to `charm.land/cvt` v1.0.1) and `hinshun/vt10x` (last release 2022).

Coverage exercised by the corpus: alt-screen (`?1049h`), mouse modes (`1000/1002/1003/1006/1016`), bracketed paste (`2004`), synchronized output (`2026`), focus reporting (`1004`), kitty-keyboard probe (`?u`), truecolor SGR, wide/box-drawing glyphs (`⠧ ┃ ╹ ▀ █`), OSC title/notification, and DA1/CPR/OSC queries.

Pass/fail threshold: every corpus screen must render with visible content identical to the other candidate and no dropped rows.

Result: **both emulators are content-identical on every capture** (verified by diffing rendered grids). 

**Decision: `charm.land/cvt` v1.0.1.** It is the maintained successor of the spec's preferred candidate (`charmbracelet/x/vt`), belongs to the same bubbletea family, and has the richer API we need: cell access, alt-screen inspection, damage tracking, scrollback, and a query-response pipe (which must be drained, and which lets the emulator answer DA1/CPR when detached).

## Waiting patterns (preliminary)

| Agent | State | Pattern | Confidence |
| --- | --- | --- | --- |
| opencode | waiting (idle prompt) | `Ask anything…` in the bottom region | medium - idle prompt recorded |
| opencode | working | unknown - needs a live prompt run | gap |
| claude | menu / onboarding | `❯ ` selection marker plus option list | low - onboarding screen only |
| claude | waiting (prompt) | not captured - completing onboarding writes agent config | gap |
| codex | permission dialog | `› 1\.` plus `enter continue` | medium - trust dialog recorded |
| codex | waiting (prompt) | not captured - accepting trust writes agent config | gap |
| gemini | any | not installed on this machine | gap |

Working-state patterns need authenticated interactive runs; that is a follow-up inside Task 16, and the confidence rules already treat pattern-only matches as medium rather than high.

## Corpus

Rendered screens (metadata header stripped) live in `internal/agent/testdata/`:

- `opencode-idle-prompt.screen` - full OpenCode TUI at the input prompt
- `codex-trust-dialog.screen` - Codex folder-trust permission dialog
- `claude-theme-picker.screen` - Claude Code onboarding menu

## Side effects deliberately avoided

No onboarding was completed and no trust prompt was accepted, because both write agent configuration on the user's machine.
