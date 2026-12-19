package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/ibro-3/amux/internal/config"
)

func TestBuiltin(t *testing.T) {
	for _, name := range []string{"claude", "opencode", "codex", "gemini"} {
		def, ok := Builtin(name)
		if !ok {
			t.Fatalf("Builtin(%q) not found", name)
		}
		if def.Command == "" {
			t.Errorf("%s: empty command", name)
		}
	}
	if _, ok := Builtin("nope"); ok {
		t.Error("Builtin(nope) reported ok")
	}
}

func TestBuiltinOpencodePromptPattern(t *testing.T) {
	def, _ := Builtin("opencode")
	if !strings.Contains(def.PromptPattern, "Ask anything") {
		t.Errorf("opencode prompt pattern = %q, want the captured idle prompt", def.PromptPattern)
	}
}

func TestNames(t *testing.T) {
	got := strings.Join(Names(), ",")
	want := "claude,codex,gemini,opencode"
	if got != want {
		t.Errorf("Names() = %q, want %q", got, want)
	}
}

func TestResolveUnknown(t *testing.T) {
	_, err := Resolve("nope", config.Default())
	if err == nil {
		t.Fatal("Resolve(nope) returned no error")
	}
	if !strings.Contains(err.Error(), "claude") {
		t.Errorf("error %q does not list available agents", err)
	}
}

func TestResolveOverride(t *testing.T) {
	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{
		"claude": {
			PromptPattern: "custom-prompt",
			Args:          []string{"--model", "opus"},
			Env:           map[string]string{"KEY": "v"},
			PromptDelay:   config.Duration(100 * time.Millisecond),
		},
	}

	def, err := Resolve("claude", cfg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if def.Command != "claude" {
		t.Errorf("command = %q, want base value claude", def.Command)
	}
	if def.PromptPattern != "custom-prompt" {
		t.Errorf("prompt pattern = %q, want override", def.PromptPattern)
	}
	if len(def.Args) != 2 || def.Args[1] != "opus" {
		t.Errorf("args = %v, want override", def.Args)
	}
	if def.Env["KEY"] != "v" {
		t.Errorf("env = %v, want override", def.Env)
	}
	if def.PromptDelay.Value() != 100*time.Millisecond {
		t.Errorf("prompt delay = %v, want 100ms", def.PromptDelay.Value())
	}
}

func TestResolveUserDefined(t *testing.T) {
	cfg := config.Default()
	cfg.Agents = map[string]config.Agent{
		"my-agent": {Command: "my-agent", Args: []string{"--flag"}},
	}

	def, err := Resolve("my-agent", cfg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if def.Command != "my-agent" || len(def.Args) != 1 {
		t.Errorf("definition = %+v, want the user-defined one", def)
	}
}

func TestMergeEnv(t *testing.T) {
	base := config.Agent{Env: map[string]string{"A": "1", "B": "2"}}
	override := config.Agent{Env: map[string]string{"B": "3"}}

	got := merge(base, override)
	if got.Env["A"] != "1" || got.Env["B"] != "3" {
		t.Errorf("env = %v, want map merge with override winning", got.Env)
	}
	if base.Env["B"] != "2" {
		t.Error("merge mutated the base definition")
	}
}
