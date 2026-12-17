// Package config loads and validates amux's TOML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// Config is the parsed amux configuration. Every field is optional; zero
// values are filled from Default.
type Config struct {
	Defaults Defaults          `toml:"defaults"`
	Agents   map[string]Agent  `toml:"agents"`
	Keys     map[string]string `toml:"keys"`

	// Warnings collects non-fatal problems (unknown keys, v0.2-only
	// options) for the caller to surface. It is never read from the file.
	Warnings []string `toml:"-"`
}

// Defaults are process-wide settings.
type Defaults struct {
	Prefix            string `toml:"prefix"`
	WorktreeDir       string `toml:"worktree_dir"`
	RetentionSessions int    `toml:"retention_sessions"`
	RetentionBytes    int64  `toml:"retention_bytes"`
	AttachReplay      int    `toml:"attach_replay"`
}

// Agent is a per-agent CLI definition and detection configuration.
type Agent struct {
	Command        string            `toml:"command"`
	Args           []string          `toml:"args"`
	Env            map[string]string `toml:"env"`
	ReadyPattern   string            `toml:"ready_pattern"`
	PromptPattern  string            `toml:"prompt_pattern"`
	WorkingPattern string            `toml:"working_pattern"`
	PromptDelay    Duration          `toml:"prompt_delay"`
	ResumeArgs     []string          `toml:"resume_args"`
	Supervised     bool              `toml:"supervised"`
	// BottomLines is how many screen rows the detector reads (0 = default 8).
	BottomLines int `toml:"bottom_lines"`
}

// Duration is a time.Duration parsed from TOML strings like "250ms".
type Duration time.Duration

// UnmarshalText implements encoding.TextUnmarshaler for TOML decoding.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Value returns the underlying time.Duration.
func (d Duration) Value() time.Duration { return time.Duration(d) }

// KeyActions is the set of prefix actions a [keys] entry may override.
var KeyActions = map[string]struct{}{
	"switch_next": {},
	"switch_prev": {},
	"detach":      {},
	"fanout":      {},
	"kill":        {},
	"restart":     {},
	"filter":      {},
	"help":        {},
	"mark":        {},
}

var agentNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// DefaultPath returns the platform configuration file location.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "config.toml"
	}
	return filepath.Join(dir, "amux", "config.toml")
}

// DefaultStateDir returns the platform state directory for amux. It holds
// session metadata, logs and the running daemon's socket record.
func DefaultStateDir() string {
	if dir := os.Getenv("AMUX_STATE_DIR"); dir != "" {
		return dir
	}
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "amux")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "amux-state")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "amux", "state")
	}
	return filepath.Join(home, ".local", "state", "amux")
}

// Load reads path on top of the defaults. A missing file is not an error.
func Load(path string) (Config, error) {
	cfg := Default()

	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return Config{}, fmt.Errorf("config: load %s: %w", path, err)
	}
	cfg.Warnings = nil

	for _, key := range md.Undecoded() {
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("config: unknown key %q ignored", key.String()))
	}

	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) validate() error {
	var errs []error

	if _, err := ParsePrefix(c.Defaults.Prefix); err != nil {
		errs = append(errs, err)
	}
	if c.Defaults.RetentionSessions < 0 {
		errs = append(errs, fmt.Errorf("config: retention_sessions must be >= 0"))
	}
	if c.Defaults.RetentionBytes < 0 {
		errs = append(errs, fmt.Errorf("config: retention_bytes must be >= 0"))
	}
	if c.Defaults.AttachReplay < 0 {
		errs = append(errs, fmt.Errorf("config: attach_replay must be >= 0"))
	}

	for name, a := range c.Agents {
		if !agentNameRE.MatchString(name) {
			errs = append(errs, fmt.Errorf("config: agent %q: invalid name (want lowercase letters, digits and dashes, max 32)", name))
		}
		for _, p := range []struct{ field, expr string }{
			{"ready_pattern", a.ReadyPattern},
			{"prompt_pattern", a.PromptPattern},
			{"working_pattern", a.WorkingPattern},
		} {
			if p.expr == "" {
				continue
			}
			if _, err := regexp.Compile(p.expr); err != nil {
				errs = append(errs, fmt.Errorf("config: agent %q: %s: %w", name, p.field, err))
			}
		}
		if a.Supervised {
			c.Warnings = append(c.Warnings, fmt.Sprintf("config: agent %q: supervised is a v0.2 option, ignored in v0.1", name))
		}
	}

	for action, key := range c.Keys {
		if _, ok := KeyActions[action]; !ok {
			errs = append(errs, fmt.Errorf("config: keys: unknown action %q", action))
			continue
		}
		if utf8.RuneCountInString(key) != 1 {
			errs = append(errs, fmt.Errorf("config: keys: action %q: %q must be a single key", action, key))
		}
	}

	return errors.Join(errs...)
}

// ParsePrefix converts a prefix notation like "C-a" or "^B" into a single
// control byte. ESC and NUL are rejected: ESC collides with escape-sequence
// parsing and NUL is the zero value.
func ParsePrefix(s string) (byte, error) {
	if len(s) == 1 && s[0] < 0x20 {
		if s[0] == 0 || s[0] == 0x1b {
			return 0, fmt.Errorf("config: prefix %q: ESC and NUL are not usable", s)
		}
		return s[0], nil
	}

	var rest string
	switch {
	case strings.HasPrefix(s, "C-"), strings.HasPrefix(s, "c-"):
		rest = s[2:]
	case strings.HasPrefix(s, "^"):
		rest = s[1:]
	default:
		return 0, fmt.Errorf("config: prefix %q: want C-x or ^X notation", s)
	}
	if len(rest) != 1 {
		return 0, fmt.Errorf("config: prefix %q: want exactly one key after the modifier", s)
	}

	var b byte
	switch r := rest[0]; {
	case r >= 'a' && r <= 'z':
		b = r - 'a' + 1
	case r >= 'A' && r <= 'Z':
		b = r - 'A' + 1
	case r == '@':
		b = 0
	case r == '[':
		b = 0x1b
	case r == '\\':
		b = 0x1c
	case r == ']':
		b = 0x1d
	case r == '^':
		b = 0x1e
	case r == '_':
		b = 0x1f
	default:
		return 0, fmt.Errorf("config: prefix %q: unsupported key %q", s, rest)
	}
	if b == 0 || b == 0x1b {
		return 0, fmt.Errorf("config: prefix %q: ESC and NUL are not usable", s)
	}
	return b, nil
}
