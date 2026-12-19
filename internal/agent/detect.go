package agent

import (
	"fmt"
	"regexp"

	"github.com/ibro-3/amux/internal/config"
)

// State is the detector's read of an agent screen.
type State int

const (
	// StateUnknown means the screen says nothing conclusive.
	StateUnknown State = iota
	// StateBusy means the agent is visibly working.
	StateBusy
	// StateWaiting means the agent is blocked on the user.
	StateWaiting
)

// Confidence qualifies a heuristic verdict. Only medium and above may
// change a session status.
type Confidence int

const (
	// ConfidenceNone means no evidence.
	ConfidenceNone Confidence = iota
	ConfidenceLow
	ConfidenceMedium
	ConfidenceHigh
)

// Verdict is one detector opinion.
type Verdict struct {
	State      State
	Confidence Confidence
}

// Detector matches an agent's configured patterns against a screen region.
type Detector struct {
	prompt  *regexp.Regexp
	working *regexp.Regexp
}

// NewDetector compiles an agent's detection patterns. Empty patterns are
// allowed: they simply never match.
func NewDetector(def config.Agent) (*Detector, error) {
	d := &Detector{}
	if def.PromptPattern != "" {
		re, err := regexp.Compile(def.PromptPattern)
		if err != nil {
			return nil, fmt.Errorf("agent: prompt_pattern: %w", err)
		}
		d.prompt = re
	}
	if def.WorkingPattern != "" {
		re, err := regexp.Compile(def.WorkingPattern)
		if err != nil {
			return nil, fmt.Errorf("agent: working_pattern: %w", err)
		}
		d.working = re
	}
	return d, nil
}

// Evaluate reads the bottom lines of a screen. A working indicator always
// wins over a prompt: agent TUIs leave their input box visible while
// working, so a prompt match alone proves nothing while a spinner is up.
//
// Patterns match per line against the line as displayed and against the line
// with one trailing space, because screens are right-trimmed but prompt
// patterns usually end in a space ("❯ ").
func (d *Detector) Evaluate(lines []string) Verdict {
	if matchAny(d.working, lines) {
		return Verdict{State: StateBusy, Confidence: ConfidenceMedium}
	}
	if matchAny(d.prompt, lines) {
		return Verdict{State: StateWaiting, Confidence: ConfidenceMedium}
	}
	return Verdict{State: StateUnknown, Confidence: ConfidenceNone}
}

// matchAny reports whether re matches any line, with or without one
// trailing space.
func matchAny(re *regexp.Regexp, lines []string) bool {
	if re == nil {
		return false
	}
	for _, line := range lines {
		if re.MatchString(line) || re.MatchString(line+" ") {
			return true
		}
	}
	return false
}

// DefaultBottomLines is the smallest region the detector reads when not
// configured.
const DefaultBottomLines = 8

// maxBottomLines bounds the default region on tall screens.
const maxBottomLines = 24

// BottomLines returns how many bottom rows the detector should read for def
// on a screen of the given height. The default is the bottom half of the
// screen (agent input boxes are bottom-anchored but not necessarily on the
// last line), clamped to [8, 24]; a configured value wins.
func BottomLines(def config.Agent, rows int) int {
	n := def.BottomLines
	if n <= 0 {
		n = rows / 2
		if n < DefaultBottomLines {
			n = DefaultBottomLines
		}
		if n > maxBottomLines {
			n = maxBottomLines
		}
	}
	if n > rows {
		n = rows
	}
	return n
}
