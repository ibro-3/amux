// Package agent defines built-in agent CLIs, their configuration and the
// waiting-for-input detection rules.
package agent

import (
	"fmt"
	"sort"

	"github.com/ibro-3/amux/internal/config"
)

// Builtin returns the shipped definition for name.
func Builtin(name string) (config.Agent, bool) {
	def, ok := builtins()[name]
	return def, ok
}

// Names returns the shipped agent names, sorted.
func Names() []string {
	all := builtins()
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Resolve returns the effective definition for name: the shipped definition
// merged with the user's override, or a purely user-defined agent.
func Resolve(name string, cfg config.Config) (config.Agent, error) {
	override, hasOverride := cfg.Agents[name]

	base, ok := Builtin(name)
	if !ok {
		if hasOverride {
			return override, nil
		}
		return config.Agent{}, fmt.Errorf("agent: unknown agent %q (available: %v)", name, Names())
	}
	if !hasOverride {
		return base, nil
	}
	return merge(base, override), nil
}

// merge layers a user override over a built-in definition. Zero values mean
// "not set" and keep the base value; maps merge key-wise.
func merge(base, override config.Agent) config.Agent {
	if override.Command != "" {
		base.Command = override.Command
	}
	if len(override.Args) > 0 {
		base.Args = override.Args
	}
	if len(override.Env) > 0 {
		env := make(map[string]string, len(base.Env)+len(override.Env))
		for k, v := range base.Env {
			env[k] = v
		}
		for k, v := range override.Env {
			env[k] = v
		}
		base.Env = env
	}
	if override.ReadyPattern != "" {
		base.ReadyPattern = override.ReadyPattern
	}
	if override.PromptPattern != "" {
		base.PromptPattern = override.PromptPattern
	}
	if override.WorkingPattern != "" {
		base.WorkingPattern = override.WorkingPattern
	}
	if override.PromptDelay != 0 {
		base.PromptDelay = override.PromptDelay
	}
	if len(override.ResumeArgs) > 0 {
		base.ResumeArgs = override.ResumeArgs
	}
	base.Supervised = base.Supervised || override.Supervised
	return base
}
