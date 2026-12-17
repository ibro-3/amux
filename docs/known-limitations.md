# Known limitations (v0.1)

Documented trade-offs, not bugs to report silently:

- **Escaped descendants** - processes that `setsid` or double-fork away from an agent's process group can survive a kill. `amux orphans` finds and offers to terminate what still carries the session's `AMUX_SESSION` marker (Linux `/proc`; macOS is best effort).
- **Log holes** - if the disk cannot keep up, the log writer drops bytes and records a marker. Replay stops at the hole and resumes with a terminal reset, so the reconstructed screen may be imperfect after a hole.
- **Replayed terminal queries** - a query embedded in replayed history can be answered by your real terminal and consumed by the agent as fresh input. Attaching resizes the PTY, which usually forces a full repaint.
- **macOS durability** - state writes use `F_FULLFSYNC` on macOS and there is no directory fsync, so the atomic-rename guarantee is slightly weaker there.
- **Query answering** - the daemon's screen model discards terminal queries (DA1, CPR, OSC colors). A detached agent that blocks on one can appear stuck. tmux answers these; amux does not yet.
- **`daemon.log`** - not rotated yet.
- **Viewer liveness** - a viewer that stops reading is dropped only by the flow-control window, not by an idle timeout.
- **Fan-out queue** - `--queue-if-busy` waits client-side, and queued prompts do not survive a daemon restart.
- **Detection accuracy** - patterns come from the spike corpus; agents without recorded patterns are not detected as waiting. Adapters (v0.2) will add exact events.
- **Restart binding** - the TUI has no restart key yet; auto-restart is v0.2.
- **Tags and groups** - deferred, not promised.

# Deferred to v0.2

- Native hook adapters via authenticated `amux hook` (Claude Code first, all four agents capability permitting)
- Auto-restart with capped backoff for supervised agents
- Tags and groups in the sidebar
