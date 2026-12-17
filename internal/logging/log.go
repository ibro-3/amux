package logging

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Defaults for a session log.
const (
	DefaultSegmentSize = 500 << 20
	DefaultQueueBytes  = 64 << 20
)

// Config configures a session log.
type Config struct {
	// Dir is the session's log directory. It is created with mode 0700.
	Dir string
	// SegmentSize rotates the raw segments after this many bytes.
	SegmentSize int64
	// QueueBytes bounds buffered bytes before writes are dropped.
	QueueBytes int64
}

type work struct {
	data    []byte
	seq     uint64
	rec     *IndexRecord
	ev      *Event
	barrier chan struct{}
}

// Session writes one agent session's raw PTY output, index and events.
//
// Write, Resize and Event never block: when the writer cannot keep up, bytes
// are dropped and reported through Dropped and a dropped marker in the index.
type Session struct {
	dir         string
	segmentSize int64
	queueBytes  int64

	work chan work
	done chan struct{}

	mu            sync.Mutex
	nextSeq       uint64
	pending       int64
	dropped       int64
	markerWritten int64
	closed        bool
	err           error

	// Owned by the writer goroutine.
	seg     *os.File
	segID   uint64
	segSize int64
	idx     *os.File
	idxBuf  *bufio.Writer
	events  *os.File
	evBuf   *bufio.Writer
}

// Open starts a session log in cfg.Dir, resuming from existing files when
// present.
func Open(cfg Config) (*Session, error) {
	s, err := newSession(cfg)
	if err != nil {
		return nil, err
	}
	s.start()
	return s, nil
}

func newSession(cfg Config) (*Session, error) {
	if cfg.Dir == "" {
		return nil, errors.New("logging: dir is required")
	}
	if cfg.SegmentSize <= 0 {
		cfg.SegmentSize = DefaultSegmentSize
	}
	if cfg.QueueBytes <= 0 {
		cfg.QueueBytes = DefaultQueueBytes
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("logging: create dir: %w", err)
	}
	// MkdirAll does not tighten an existing directory; logs hold everything
	// the agents printed, so 0700 is enforced.
	if err := os.Chmod(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("logging: secure dir: %w", err)
	}

	s := &Session{
		dir:         cfg.Dir,
		segmentSize: cfg.SegmentSize,
		queueBytes:  cfg.QueueBytes,
		work:        make(chan work, 1024),
		done:        make(chan struct{}),
	}

	var err error
	if s.idx, err = openAppend(filepath.Join(s.dir, "pty.idx")); err != nil {
		return nil, err
	}
	if s.events, err = openAppend(filepath.Join(s.dir, "events.jsonl")); err != nil {
		return nil, err
	}
	s.idxBuf = bufio.NewWriter(s.idx)
	s.evBuf = bufio.NewWriter(s.events)

	if err := s.resume(); err != nil {
		return nil, err
	}
	return s, nil
}

func openAppend(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("logging: open %s: %w", path, err)
	}
	return f, nil
}

func (s *Session) segmentPath(id uint64) string {
	return filepath.Join(s.dir, fmt.Sprintf("pty-%06d.raw", id))
}

// resume continues sequence, segment and offset numbering from an existing
// log so a restarted daemon appends instead of overwriting.
func (s *Session) resume() error {
	data, err := os.ReadFile(filepath.Join(s.dir, "pty.idx"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("logging: read index: %w", err)
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var r IndexRecord
		if err := json.Unmarshal(line, &r); err != nil {
			continue // tolerate a torn tail after a crash
		}
		if r.Kind == RecordData {
			s.nextSeq = r.Seq + uint64(r.N)
		}
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("logging: scan segments: %w", err)
	}
	for _, e := range entries {
		var id uint64
		if _, err := fmt.Sscanf(e.Name(), "pty-%06d.raw", &id); err == nil && id > s.segID {
			s.segID = id
		}
	}

	f, err := os.OpenFile(s.segmentPath(s.segID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("logging: open segment: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("logging: stat segment: %w", err)
	}
	s.seg = f
	s.segSize = fi.Size()
	return nil
}

func (s *Session) start() {
	go s.run()
}

func (s *Session) run() {
	defer close(s.done)
	for w := range s.work {
		switch {
		case w.barrier != nil:
			s.flushDropped()
			s.flushBuffers()
			close(w.barrier)
		case w.data != nil:
			s.writeData(w)
		case w.rec != nil:
			s.writeRecord(*w.rec)
		case w.ev != nil:
			s.writeEvent(*w.ev)
		}
	}
	s.flushDropped()
	s.flushBuffers()
	if s.seg != nil {
		s.seg.Close()
	}
}

// Write queues PTY output bytes. It always reports success: the log is
// best-effort, and losses are reported via Dropped and the index marker.
func (s *Session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed || len(p) == 0 {
		return len(p), nil
	}
	if s.pending+int64(len(p)) > s.queueBytes {
		s.dropped += int64(len(p))
		return len(p), nil
	}

	buf := make([]byte, len(p))
	copy(buf, p)
	w := work{data: buf, seq: s.nextSeq}
	select {
	case s.work <- w:
		s.pending += int64(len(p))
		s.nextSeq += uint64(len(p))
	default:
		s.dropped += int64(len(p))
	}
	return len(p), nil
}

// Resize records a terminal resize in the index.
func (s *Session) Resize(cols, rows int) {
	rec := IndexRecord{Kind: RecordResize, Cols: cols, Rows: rows, TS: time.Now().UnixMilli()}
	select {
	case s.work <- work{rec: &rec}:
	default:
	}
}

// Event appends an event to events.jsonl.
func (s *Session) Event(ev Event) {
	if ev.TS == 0 {
		ev.TS = time.Now().UnixMilli()
	}
	select {
	case s.work <- work{ev: &ev}:
	default:
	}
}

// Dropped reports how many bytes have been dropped so far.
func (s *Session) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// DurableSeq returns the exclusive sequence bound of bytes the writer has
// accepted (queued or already written). The replay ring may evict below it.
func (s *Session) DurableSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nextSeq
}

// Flush waits until everything queued so far has been written.
func (s *Session) Flush() error {
	barrier := make(chan struct{})
	s.work <- work{barrier: barrier}
	<-barrier

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close drains the queue, closes files and stops the writer. It must not be
// called concurrently with Flush, and Write may run concurrently only if it
// started before Close.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.work)
	s.mu.Unlock()

	<-s.done

	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *Session) setErr(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *Session) writeData(w work) {
	defer func() {
		s.mu.Lock()
		s.pending -= int64(len(w.data))
		s.mu.Unlock()
	}()

	if s.seg == nil {
		return
	}
	if s.segSize > 0 && s.segSize+int64(len(w.data)) > s.segmentSize {
		s.rotate()
		if s.seg == nil {
			return
		}
	}

	off := s.segSize
	n, err := s.seg.Write(w.data)
	s.segSize += int64(n)
	if err != nil {
		s.setErr(fmt.Errorf("logging: write raw: %w", err))
		return
	}
	s.writeRecord(IndexRecord{Kind: RecordData, Seq: w.seq, Seg: s.segID, Off: off, N: int64(n), TS: time.Now().UnixMilli()})
}

func (s *Session) rotate() {
	if s.seg != nil {
		if err := s.seg.Close(); err != nil {
			s.setErr(fmt.Errorf("logging: close segment: %w", err))
		}
	}
	s.segID++
	s.segSize = 0
	f, err := os.OpenFile(s.segmentPath(s.segID), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		s.seg = nil
		s.setErr(fmt.Errorf("logging: create segment: %w", err))
		return
	}
	s.seg = f
}

func (s *Session) writeRecord(r IndexRecord) {
	line, err := json.Marshal(r)
	if err != nil {
		s.setErr(fmt.Errorf("logging: marshal index record: %w", err))
		return
	}
	s.idxBuf.Write(line)
	s.idxBuf.WriteByte('\n')
}

func (s *Session) writeEvent(ev Event) {
	line, err := json.Marshal(ev)
	if err != nil {
		s.setErr(fmt.Errorf("logging: marshal event: %w", err))
		return
	}
	s.evBuf.Write(line)
	s.evBuf.WriteByte('\n')
}

func (s *Session) flushDropped() {
	for {
		s.mu.Lock()
		n := s.dropped - s.markerWritten
		if n <= 0 {
			s.mu.Unlock()
			return
		}
		s.markerWritten += n
		s.mu.Unlock()

		s.writeRecord(IndexRecord{Kind: RecordDropped, N: n, TS: time.Now().UnixMilli()})
		s.writeEvent(Event{Kind: EventLogDropped, Payload: map[string]any{"bytes": n}})
	}
}

func (s *Session) flushBuffers() {
	if err := s.idxBuf.Flush(); err != nil {
		s.setErr(fmt.Errorf("logging: flush index: %w", err))
	}
	if err := s.evBuf.Flush(); err != nil {
		s.setErr(fmt.Errorf("logging: flush events: %w", err))
	}
}
