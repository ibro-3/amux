package attach

// prefixAction is the scanner's decision for a run of input bytes.
type prefixAction int

const (
	// actionForward sends the bytes to the agent.
	actionForward prefixAction = iota
	// actionDetach is the local detach binding.
	actionDetach
)

// prefixEvent is one scanner decision with its payload.
type prefixEvent struct {
	action prefixAction
	data   []byte
}

// pasteStart and pasteEnd are the bracketed-paste markers.
var (
	pasteStart = []byte("\x1b[200~")
	pasteEnd   = []byte("\x1b[201~")
)

// prefixScanner turns a raw input byte stream into forward/detach events.
// It is paste-aware: the prefix byte is not interpreted inside a bracketed
// paste, and it supports the literal escape prefix-prefix.
type prefixScanner struct {
	prefix  byte
	hold    []byte
	inPaste bool
}

func newPrefixScanner(prefix byte) *prefixScanner {
	return &prefixScanner{prefix: prefix}
}

// Feed consumes input bytes and returns the resulting events. Forwarded
// bytes are coalesced per call.
func (s *prefixScanner) Feed(p []byte) []prefixEvent {
	var events []prefixEvent
	var out []byte
	flush := func() {
		if len(out) > 0 {
			events = append(events, prefixEvent{action: actionForward, data: out})
			out = nil
		}
	}

	for _, b := range p {
		if len(s.hold) > 0 {
			s.hold = append(s.hold, b)
			if ev, emit, resolved := s.resolve(); resolved {
				if ev != nil {
					flush()
					events = append(events, *ev)
				}
				out = append(out, emit...)
				s.hold = nil
			}
			continue
		}

		switch {
		case !s.inPaste && b == s.prefix:
			s.hold = []byte{b}
		case b == 0x1b:
			s.hold = []byte{b}
		default:
			out = append(out, b)
		}
	}
	flush()
	return events
}

// resolve tries to interpret the held bytes. It returns an optional action
// event, the bytes to forward, and whether the hold is settled.
func (s *prefixScanner) resolve() (*prefixEvent, []byte, bool) {
	if s.hold[0] == s.prefix {
		if len(s.hold) < 2 {
			return nil, nil, false
		}
		next := s.hold[1]
		switch next {
		case s.prefix:
			return nil, []byte{s.prefix}, true
		case 'd':
			return &prefixEvent{action: actionDetach}, nil, true
		default:
			// Unbound binding: replay the prefix and the key to the agent.
			return nil, []byte{s.prefix, next}, true
		}
	}

	// Escape collection: only bracketed-paste markers are interesting.
	for _, candidate := range [][]byte{pasteStart, pasteEnd} {
		if len(s.hold) <= len(candidate) && equalPrefix(s.hold, candidate) {
			if len(s.hold) < len(candidate) {
				return nil, nil, false
			}
			if string(candidate) == string(pasteStart) {
				s.inPaste = true
			} else {
				s.inPaste = false
			}
			return nil, s.hold, true
		}
	}
	// Not a paste marker: forward what we held.
	return nil, s.hold, true
}

func equalPrefix(have, full []byte) bool {
	if len(have) > len(full) {
		return false
	}
	for i := range have {
		if have[i] != full[i] {
			return false
		}
	}
	return true
}
