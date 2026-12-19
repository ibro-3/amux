package agent

import (
	"os"
	"strings"
	"testing"

	"github.com/ibro-3/amux/internal/config"
)

// bottomOf reads a corpus screen and returns its last n lines.
func bottomOf(t *testing.T, file string, n int) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read corpus %s: %v", file, err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if n > len(lines) {
		n = len(lines)
	}
	return lines[len(lines)-n:]
}

func TestDetectOpencodeWaiting(t *testing.T) {
	d, err := NewDetector(config.Agent{PromptPattern: `Ask anything…`})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	v := d.Evaluate(bottomOf(t, "testdata/opencode-idle-prompt.screen", BottomLines(config.Agent{}, 40)))
	if v.State != StateWaiting || v.Confidence < ConfidenceMedium {
		t.Fatalf("verdict = %+v, want waiting at medium+", v)
	}
}

func TestWorkingBeatsPrompt(t *testing.T) {
	d, err := NewDetector(config.Agent{
		PromptPattern:  `Ask anything…`,
		WorkingPattern: `esc to interrupt`,
	})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}

	lines := []string{"Ask anything…", "  esc to interrupt  "}
	if v := d.Evaluate(lines); v.State != StateBusy {
		t.Fatalf("verdict = %+v, want busy", v)
	}
}

func TestNoPatternsUnknown(t *testing.T) {
	d, err := NewDetector(config.Agent{})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}
	if v := d.Evaluate([]string{"anything", "at all"}); v.State != StateUnknown || v.Confidence != ConfidenceNone {
		t.Fatalf("verdict = %+v, want unknown", v)
	}
}

func TestPromptOutsideRegionUnknown(t *testing.T) {
	d, err := NewDetector(config.Agent{PromptPattern: `Ask anything…`})
	if err != nil {
		t.Fatalf("NewDetector: %v", err)
	}
	// The prompt is not in the passed region (callers pass the bottom rows).
	if v := d.Evaluate([]string{"some output", "more output"}); v.State != StateUnknown {
		t.Fatalf("verdict = %+v, want unknown", v)
	}
}

func TestBottomLines(t *testing.T) {
	if got := BottomLines(config.Agent{}, 40); got != 20 {
		t.Errorf("default on 40 rows = %d, want 20", got)
	}
	if got := BottomLines(config.Agent{}, 3); got != 3 {
		t.Errorf("capped to screen = %d, want 3", got)
	}
	if got := BottomLines(config.Agent{}, 100); got != 24 {
		t.Errorf("clamped on tall screen = %d, want 24", got)
	}
	if got := BottomLines(config.Agent{BottomLines: 12}, 40); got != 12 {
		t.Errorf("configured = %d, want 12", got)
	}
}

func TestNewDetectorInvalidPattern(t *testing.T) {
	if _, err := NewDetector(config.Agent{PromptPattern: "(unclosed"}); err == nil {
		t.Error("invalid pattern accepted")
	}
}
