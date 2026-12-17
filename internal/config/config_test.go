package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefaults(t *testing.T) {
	c := Default()

	if c.Defaults.Prefix != "C-a" {
		t.Errorf("prefix = %q, want C-a", c.Defaults.Prefix)
	}
	if c.Defaults.RetentionSessions != 20 {
		t.Errorf("retention_sessions = %d, want 20", c.Defaults.RetentionSessions)
	}
	if c.Defaults.RetentionBytes != 500<<20 {
		t.Errorf("retention_bytes = %d, want %d", c.Defaults.RetentionBytes, 500<<20)
	}
	if c.Defaults.AttachReplay != 2<<20 {
		t.Errorf("attach_replay = %d, want %d", c.Defaults.AttachReplay, 2<<20)
	}
	if len(c.Agents) != 0 || len(c.Keys) != 0 {
		t.Errorf("defaults carry user overrides: agents=%v keys=%v", c.Agents, c.Keys)
	}
}

func TestLoadMissingFile(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Defaults.Prefix != "C-a" {
		t.Errorf("prefix = %q, want default C-a", c.Defaults.Prefix)
	}
}

func TestLoadFull(t *testing.T) {
	c, err := Load("testdata/config.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := c.Defaults.Prefix; got != "C-b" {
		t.Errorf("prefix = %q, want C-b", got)
	}
	if got := c.Defaults.WorktreeDir; got != "/tmp/wt" {
		t.Errorf("worktree_dir = %q, want /tmp/wt", got)
	}
	if got := c.Defaults.RetentionSessions; got != 5 {
		t.Errorf("retention_sessions = %d, want 5", got)
	}
	if got := c.Defaults.RetentionBytes; got != 1048576 {
		t.Errorf("retention_bytes = %d, want 1048576", got)
	}
	if got := c.Defaults.AttachReplay; got != 4096 {
		t.Errorf("attach_replay = %d, want 4096", got)
	}

	claude, ok := c.Agents["claude"]
	if !ok {
		t.Fatal("agent claude missing")
	}
	if claude.Command != "claude" {
		t.Errorf("command = %q, want claude", claude.Command)
	}
	if len(claude.Args) != 2 || claude.Args[0] != "--model" {
		t.Errorf("args = %v, want [--model sonnet]", claude.Args)
	}
	if got := claude.PromptDelay.Value(); got != 250*time.Millisecond {
		t.Errorf("prompt_delay = %v, want 250ms", got)
	}
	if len(claude.ResumeArgs) != 1 || claude.ResumeArgs[0] != "--continue" {
		t.Errorf("resume_args = %v, want [--continue]", claude.ResumeArgs)
	}
	if !claude.Supervised {
		t.Error("supervised = false, want true")
	}
	if got := claude.Env["ANTHROPIC_API_KEY"]; got != "sk-test" {
		t.Errorf("env = %q, want sk-test", got)
	}

	if got := c.Keys["detach"]; got != "x" {
		t.Errorf("keys[detach] = %q, want x", got)
	}
}

func TestParsePrefix(t *testing.T) {
	cases := []struct {
		in      string
		want    byte
		wantErr bool
	}{
		{"C-a", 0x01, false},
		{"C-A", 0x01, false},
		{"^B", 0x02, false},
		{"C-b", 0x02, false},
		{"C-\\", 0x1c, false},
		{"x", 0, true},
		{"", 0, true},
		{"C-[", 0, true}, // ESC collides with escape-sequence parsing
		{"C-@", 0, true}, // NUL
		{"C-?", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParsePrefix(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParsePrefix(%q) = 0x%02x, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParsePrefix: %v", err)
			}
			if got != tc.want {
				t.Errorf("prefix = 0x%02x, want 0x%02x", got, tc.want)
			}
		})
	}
}

func TestLoadInvalidPrefix(t *testing.T) {
	_, err := Load(writeConfig(t, "[defaults]\nprefix = \"C-[\"\n"))
	if err == nil {
		t.Fatal("Load accepted ESC as prefix")
	}
	if !strings.Contains(err.Error(), "prefix") {
		t.Errorf("error %q does not mention prefix", err)
	}
}

func TestLoadInvalidAgentName(t *testing.T) {
	_, err := Load(writeConfig(t, "[agents.\"Bad_Name\"]\ncommand = \"x\"\n"))
	if err == nil {
		t.Fatal("Load accepted an invalid agent name")
	}
}

func TestLoadInvalidPattern(t *testing.T) {
	_, err := Load(writeConfig(t, "[agents.claude]\nprompt_pattern = \"(unclosed\"\n"))
	if err == nil {
		t.Fatal("Load accepted an invalid regex")
	}
}

func TestLoadUnknownKeysWarn(t *testing.T) {
	c, err := Load(writeConfig(t, "[defaults]\nnot_a_key = 1\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(c.Warnings) == 0 {
		t.Fatal("no warning for unknown key")
	}
	if !strings.Contains(strings.Join(c.Warnings, "\n"), "not_a_key") {
		t.Errorf("warnings %v do not mention not_a_key", c.Warnings)
	}
}

func TestLoadSupervisedWarns(t *testing.T) {
	c, err := Load(writeConfig(t, "[agents.claude]\nsupervised = true\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.Contains(strings.Join(c.Warnings, "\n"), "v0.2") {
		t.Errorf("warnings %v do not mention v0.2", c.Warnings)
	}
}

func TestLoadInvalidKeyOverride(t *testing.T) {
	if _, err := Load(writeConfig(t, "[keys]\nnot_an_action = \"x\"\n")); err == nil {
		t.Error("Load accepted an unknown key action")
	}
	if _, err := Load(writeConfig(t, "[keys]\ndetach = \"xy\"\n")); err == nil {
		t.Error("Load accepted a multi-rune key")
	}
}
