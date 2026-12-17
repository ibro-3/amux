package daemon

import "sync"

// Ring is a bounded byte ring that remembers the sequence number of every
// byte and only evicts bytes the log writer has already accepted. When the
// log lags, the ring grows past its capacity rather than losing replayable
// bytes (the log queue itself is bounded).
type Ring struct {
	mu       sync.Mutex
	buf      []byte
	startSeq uint64 // seq of buf[0]
	endSeq   uint64 // seq one past the last byte
	durable  uint64 // exclusive seq bound the log has accepted
	capacity int
}

// NewRing returns a ring holding roughly capacity bytes.
func NewRing(capacity int) *Ring {
	if capacity <= 0 {
		capacity = 1
	}
	return &Ring{capacity: capacity}
}

// Write appends p to the ring and evicts what the log no longer needs.
func (r *Ring) Write(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.buf = append(r.buf, p...)
	r.endSeq += uint64(len(p))
	r.evictLocked()
}

// SetDurable records that the log accepted every byte below seq, then
// evicts.
func (r *Ring) SetDurable(seq uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if seq > r.durable {
		r.durable = seq
	}
	r.evictLocked()
}

func (r *Ring) evictLocked() {
	over := len(r.buf) - r.capacity
	if over <= 0 {
		return
	}
	evictable := 0
	if r.durable > r.startSeq {
		evictable = int(min(r.durable-r.startSeq, uint64(over)))
	}
	if evictable <= 0 {
		return
	}
	r.buf = r.buf[evictable:]
	r.startSeq += uint64(evictable)

	// Drop the oversized backing array once most of it is empty.
	if cap(r.buf) > 2*r.capacity && len(r.buf) < cap(r.buf)/2 {
		compact := make([]byte, len(r.buf), r.capacity)
		copy(compact, r.buf)
		r.buf = compact
	}
}

// Slice returns a copy of the bytes in [from, to) if all of them are still
// retained.
func (r *Ring) Slice(from, to uint64) ([]byte, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if from < r.startSeq || to > r.endSeq || from > to {
		return nil, false
	}
	out := make([]byte, to-from)
	copy(out, r.buf[from-r.startSeq:to-r.startSeq])
	return out, true
}

// Range returns the retained sequence range [start, end).
func (r *Ring) Range() (start, end uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.startSeq, r.endSeq
}
