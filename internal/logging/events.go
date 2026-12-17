package logging

// Event kinds written to events.jsonl. The daemon's live event bus uses the
// same vocabulary.
const (
	EventSessionCreated     = "session.created"
	EventSessionUpdated     = "session.updated"
	EventSessionRemoved     = "session.removed"
	EventStatusChanged      = "status.changed"
	EventPromptSent         = "prompt.sent"
	EventProcessExited      = "process.exited"
	EventWorktreeCreated    = "worktree.created"
	EventWorktreeCleaned    = "worktree.cleaned"
	EventRestoreCompleted   = "restore.completed"
	EventLogDropped         = "log.dropped"
	EventClientConnected    = "client.connected"
	EventClientDisconnected = "client.disconnected"
)

// Event is one line of a session's events.jsonl.
type Event struct {
	// TS is unix milliseconds; filled in when zero.
	TS      int64          `json:"ts"`
	Kind    string         `json:"kind"`
	Session string         `json:"session,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}
