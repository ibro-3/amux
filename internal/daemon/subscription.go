package daemon

import (
	"fmt"
	"sync"
	"time"

	"github.com/ibro-3/amux/internal/protocol"
)

// idleTimeout bounds how long a subscription may make no progress.
const idleTimeout = 60 * time.Second

// subscription streams one session's output to one client under a bounded
// flow-control window. It never blocks the session reader: when the client
// falls behind the replay ring, the subscription ends with a gap event.
type subscription struct {
	id     protocol.Subscription
	sess   *Session
	c      *client
	window int64

	mu     sync.Mutex
	sent   uint64 // next sequence number to send
	acked  uint64 // exclusive acknowledgment bound
	once   sync.Once
	stopCh chan struct{}
	ackCh  chan struct{}
}

func newSubscription(id protocol.Subscription, sess *Session, c *client, window int64) *subscription {
	return &subscription{
		id:     id,
		sess:   sess,
		c:      c,
		window: window,
		stopCh: make(chan struct{}),
		ackCh:  make(chan struct{}, 1),
	}
}

// stop ends the subscription; safe to call multiple times.
func (sub *subscription) stop() {
	sub.once.Do(func() { close(sub.stopCh) })
}

// ack records a cumulative acknowledgment. Seq is an exclusive bound and
// must lie between the previous ack and the bytes already sent.
func (sub *subscription) ack(seq uint64) error {
	sub.mu.Lock()
	defer sub.mu.Unlock()

	if seq < sub.acked || seq > sub.sent {
		return fmt.Errorf("daemon: invalid ack %d (acked %d, sent %d)", seq, sub.acked, sub.sent)
	}
	sub.acked = seq
	select {
	case sub.ackCh <- struct{}{}:
	default:
	}
	return nil
}

func (sub *subscription) run() {
	for {
		sub.mu.Lock()
		next, acked := sub.sent, sub.acked
		sub.mu.Unlock()

		if avail := sub.window - int64(next-acked); avail <= 0 {
			select {
			case <-sub.ackCh:
			case <-sub.stopCh:
				return
			case <-sub.c.done:
				return
			case <-time.After(idleTimeout):
				// No progress: drop the subscription instead of
				// holding the session hostage.
				return
			}
			continue
		}

		start, end := sub.sess.Ring().Range()
		if next < start {
			if f, err := frameOf(protocol.TypeEvent, protocol.Event{Session: sub.sess.Name(), Kind: "subscription.gap"}); err == nil {
				sub.c.sendCtrl(f)
			}
			return
		}
		if next >= end {
			select {
			case <-sub.sess.OutputSignal():
			case <-sub.stopCh:
				return
			case <-sub.c.done:
				return
			}
			continue
		}

		sub.mu.Lock()
		avail := sub.window - int64(sub.sent-sub.acked)
		sub.mu.Unlock()

		n := uint64(min(avail, protocol.MaxDataSize))
		to := min(end, next+n)
		data, ok := sub.sess.Ring().Slice(next, to)
		if !ok {
			continue // the ring moved; re-evaluate the range
		}
		frame, err := protocol.DataFrame(protocol.Data{Sub: sub.id, Seq: next, Bytes: data})
		if err != nil {
			return
		}
		if !sub.c.sendData(frame) {
			return
		}

		sub.mu.Lock()
		sub.sent = to
		sub.mu.Unlock()
	}
}
