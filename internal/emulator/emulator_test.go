package emulator

import (
	"strings"
	"testing"
	"time"
)

func TestText(t *testing.T) {
	s := New(20, 5)
	s.Write([]byte("hello\r\nworld"))

	text := s.Text()
	if !strings.Contains(text, "hello") || !strings.Contains(text, "world") {
		t.Errorf("text = %q, want hello and world", text)
	}
}

func TestAltScreen(t *testing.T) {
	s := New(20, 5)
	if s.IsAltScreen() {
		t.Fatal("alt-screen on at start")
	}
	s.Write([]byte("\x1b[?1049h"))
	if !s.IsAltScreen() {
		t.Error("alt-screen not detected")
	}
	s.Write([]byte("\x1b[?1049l"))
	if s.IsAltScreen() {
		t.Error("alt-screen exit not detected")
	}
}

func TestResizeAndBottomLines(t *testing.T) {
	s := New(20, 5)
	s.Write([]byte("top\r\nmid\r\nbottom"))

	if cols, rows := s.Size(); cols != 20 || rows != 5 {
		t.Errorf("size = %dx%d, want 20x5", cols, rows)
	}
	lines := s.BottomLines(5)
	if len(lines) != 5 {
		t.Fatalf("bottom lines = %d, want 5", len(lines))
	}
	if joined := strings.Join(lines, "\n"); !strings.Contains(joined, "bottom") {
		t.Errorf("bottom lines = %q, want them to contain bottom", joined)
	}

	s.Resize(30, 10)
	if cols, rows := s.Size(); cols != 30 || rows != 10 {
		t.Errorf("size after resize = %dx%d, want 30x10", cols, rows)
	}
}

func TestQueryNeverBlocks(t *testing.T) {
	s := New(20, 5)
	// A device-attributes query: the emulator would answer it.
	s.Write([]byte("\x1b[c"))
	s.Write([]byte("after"))
	if !strings.Contains(s.Text(), "after") {
		t.Error("write blocked or lost after a terminal query")
	}
}

func TestQueryResponses(t *testing.T) {
	s := New(20, 5)
	got := make(chan []byte, 1)
	s.SetResponseHandler(func(b []byte) {
		select {
		case got <- b:
		default:
		}
	})

	// Device Attributes query: the emulator must answer it.
	s.Write([]byte("\x1b[c"))

	select {
	case resp := <-got:
		if len(resp) == 0 {
			t.Error("empty response to DA1")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no response to DA1")
	}
}
