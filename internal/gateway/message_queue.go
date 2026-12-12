package gateway

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// PendingMessage is one accepted gateway message. Accepted is a queue-local
// monotonic order number and ID remains unique for the lifetime of the process.
type PendingMessage struct {
	ID       string    `json:"id"`
	Text     string    `json:"text"`
	Accepted uint64    `json:"accepted_order"`
	At       time.Time `json:"accepted_at"`
}

var messageQueueID atomic.Uint64

// pendingMessageQueue is an in-memory FIFO safe for concurrent producers and
// consumers. Its mutex defines acceptance order: the operation that obtains the
// lock first receives the earlier Accepted value and is placed first.
type pendingMessageQueue struct {
	mu      sync.Mutex
	items   []PendingMessage
	next    uint64
	queueID uint64
}

func newPendingMessageQueue() *pendingMessageQueue {
	return &pendingMessageQueue{queueID: messageQueueID.Add(1)}
}

// Enqueue accepts text and returns a stable ID for this accepted message.
func (q *pendingMessageQueue) Enqueue(text string) PendingMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.next++
	m := PendingMessage{
		ID:       fmt.Sprintf("mq-%d-%d", q.queueID, q.next),
		Text:     text,
		Accepted: q.next,
		At:       time.Now().UTC(),
	}
	q.items = append(q.items, m)
	return m
}

// Peek returns the first message without removing it.
func (q *pendingMessageQueue) Peek() (PendingMessage, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return PendingMessage{}, false
	}
	return q.items[0], true
}

// Dequeue removes and returns the first message.
func (q *pendingMessageQueue) Dequeue() (PendingMessage, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return PendingMessage{}, false
	}
	m := q.items[0]
	q.items[0] = PendingMessage{}
	q.items = q.items[1:]
	if len(q.items) == 0 {
		q.items = nil
	}
	return m, true
}

// Snapshot returns a detached FIFO copy. Mutating the result does not mutate q.
func (q *pendingMessageQueue) Snapshot() []PendingMessage {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]PendingMessage(nil), q.items...)
}

// Clear removes all currently pending messages without reusing acceptance
// numbers or IDs.
func (q *pendingMessageQueue) Clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.items {
		q.items[i] = PendingMessage{}
	}
	q.items = nil
}
