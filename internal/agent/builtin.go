package agent

import "github.com/ibro-3/amux/internal/config"

// builtins holds the shipped definitions. Patterns come from the spike corpus
// (docs/spike.md); an empty pattern means "not captured yet" and the detector
// treats it as never matching at medium+ confidence. A fresh map is returned
// on every call so callers cannot mutate shared state.
func builtins() map[string]config.Agent {
	return map[string]config.Agent{
		"claude": {
			Command: "claude",
			// Prompt state not captured: completing onboarding writes agent config.
		},
		"opencode": {
			Command:       "opencode",
			PromptPattern: `Ask anything…`,
		},
		"codex": {
			Command: "codex",
			// Only the folder-trust dialog was captured, not the prompt.
		},
		"gemini": {
			Command: "gemini",
		},
	}
}
