package logging

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T, cfg Config) *Session {
	t.Helper()
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	s, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func readIndex(t *testing.T, dir string) []IndexRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "pty.idx"))
	if err != nil {
		t.Fatalf("read idx: %v", err)
	}
	var recs []IndexRecord
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r IndexRecord
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("idx line %q: %v", line, err)
		}
		recs = append(recs, r)
	}
	return recs
}

func TestWriteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir})

	if _, err := s.Write([]byte("hello ")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if _, err := s.Write([]byte("world")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "pty-000000.raw"))
	if err != nil {
		t.Fatalf("read raw: %v", err)
	}
	if string(raw) != "hello world" {
		t.Errorf("raw = %q, want %q", raw, "hello world")
	}
}

func TestIndexRecords(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir})

	s.Write([]byte("abc"))
	s.Write([]byte("defg"))
	s.Resize(100, 40)
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	recs := readIndex(t, dir)
	if len(recs) != 3 {
		t.Fatalf("records = %d, want 3: %+v", len(recs), recs)
	}
	if r := recs[0]; r.Kind != RecordData || r.Seq != 0 || r.Seg != 0 || r.Off != 0 || r.N != 3 {
		t.Errorf("record 0 = %+v, want data seq=0 seg=0 off=0 n=3", r)
	}
	if r := recs[1]; r.Kind != RecordData || r.Seq != 3 || r.Off != 3 || r.N != 4 {
		t.Errorf("record 1 = %+v, want data seq=3 off=3 n=4", r)
	}
	if r := recs[2]; r.Kind != RecordResize || r.Cols != 100 || r.Rows != 40 {
		t.Errorf("record 2 = %+v, want resize 100x40", r)
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir, SegmentSize: 4})

	s.Write([]byte("aaaa"))
	s.Write([]byte("bb"))
	s.Write([]byte("cc"))
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	recs := readIndex(t, dir)
	if r := recs[0]; r.Seg != 0 || r.Off != 0 {
		t.Errorf("record 0 = %+v, want segment 0 offset 0", r)
	}
	if r := recs[1]; r.Seg != 1 || r.Off != 0 {
		t.Errorf("record 1 = %+v, want segment 1 offset 0", r)
	}
	if r := recs[2]; r.Seg != 1 || r.Off != 2 {
		t.Errorf("record 2 = %+v, want segment 1 offset 2", r)
	}

	seg0, err := os.ReadFile(filepath.Join(dir, "pty-000000.raw"))
	if err != nil {
		t.Fatalf("read segment 0: %v", err)
	}
	if string(seg0) != "aaaa" {
		t.Errorf("segment 0 = %q, want %q", seg0, "aaaa")
	}
	seg1, err := os.ReadFile(filepath.Join(dir, "pty-000001.raw"))
	if err != nil {
		t.Fatalf("read segment 1: %v", err)
	}
	if string(seg1) != "bbcc" {
		t.Errorf("segment 1 = %q, want %q", seg1, "bbcc")
	}
}

func TestQueueOverflow(t *testing.T) {
	dir := t.TempDir()
	s, err := newSession(Config{Dir: dir, QueueBytes: 8})
	if err != nil {
		t.Fatalf("newSession: %v", err)
	}

	s.Write([]byte("12345"))
	s.Write([]byte("6789")) // 9 pending bytes > 8: dropped
	if got := s.Dropped(); got != 4 {
		t.Errorf("dropped = %d, want 4", got)
	}

	s.start()
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	recs := readIndex(t, dir)
	last := recs[len(recs)-1]
	if last.Kind != RecordDropped || last.N != 4 {
		t.Errorf("last record = %+v, want dropped n=4", last)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "pty-000000.raw"))
	if err != nil {
		t.Fatalf("read raw: %v", err)
	}
	if string(raw) != "12345" {
		t.Errorf("raw = %q, want the non-dropped bytes", raw)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestEvent(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir})

	s.Event(Event{Kind: EventStatusChanged, Payload: map[string]any{"to": "waiting"}})
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	var ev Event
	if err := json.Unmarshal(bytes.TrimSpace(data), &ev); err != nil {
		t.Fatalf("events line %q: %v", data, err)
	}
	if ev.Kind != EventStatusChanged {
		t.Errorf("kind = %q, want %q", ev.Kind, EventStatusChanged)
	}
	if ev.Payload["to"] != "waiting" {
		t.Errorf("payload = %v, want to=waiting", ev.Payload)
	}
	if ev.TS == 0 {
		t.Error("timestamp not set")
	}
}

func TestFileModes(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir})
	s.Write([]byte("x"))
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Errorf("dir mode = %o, want 700", perm)
	}
	for _, name := range []string{"pty-000000.raw", "pty.idx", "events.jsonl"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, perm)
		}
	}
}

func TestReopenResumes(t *testing.T) {
	dir := t.TempDir()
	s := openTest(t, Config{Dir: dir})
	s.Write([]byte("first"))
	if err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := Open(Config{Dir: dir})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	s2.Write([]byte("second"))
	if err := s2.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "pty-000000.raw"))
	if err != nil {
		t.Fatalf("read raw: %v", err)
	}
	if string(raw) != "firstsecond" {
		t.Errorf("raw = %q, want appended %q", raw, "firstsecond")
	}
	recs := readIndex(t, dir)
	if last := recs[len(recs)-1]; last.Seq != 5 {
		t.Errorf("last seq = %d, want 5 (resumed)", last.Seq)
	}
}

func TestPrune(t *testing.T) {
	root := t.TempDir()
	base := time.Now().Add(-time.Hour)

	mk := func(name string, size int, age time.Duration) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "pty-000000.raw")
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := base.Add(age)
		if err := os.Chtimes(path, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	mk("a", 100, 0*time.Minute) // oldest
	mk("b", 100, 10*time.Minute)
	mk("c", 100, 20*time.Minute)
	mk("live", 100, 30*time.Minute) // newest but active

	removed, err := Prune(root, PrunePolicy{
		KeepSessions: 2,
		KeepBytes:    250,
		Active:       map[string]bool{"live": true},
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}

	// Total is 400 bytes and 4 sessions; the cap is 250 bytes with 2 kept
	// sessions, so the two oldest inactive sessions must go.
	if len(removed) != 2 || filepath.Base(removed[0]) != "a" || filepath.Base(removed[1]) != "b" {
		t.Errorf("removed = %v, want [a b]", removed)
	}
	for _, name := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Errorf("%s still exists", name)
		}
	}
	for _, name := range []string{"c", "live"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("%s removed: %v", name, err)
		}
	}
}
