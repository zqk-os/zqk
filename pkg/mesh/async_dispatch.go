package mesh

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// MessagePriority defines the scheduling priority of an async message.
type MessagePriority int

const (
	PriorityLow MessagePriority = iota
	PriorityNormal
	PriorityHigh
)

// AsyncMessage represents an asynchronous payload dispatched across the agent mesh.
type AsyncMessage struct {
	ID        string          `json:"id"`
	Priority  MessagePriority `json:"priority"`
	Payload   []byte          `json:"payload"`
	Timestamp time.Time       `json:"timestamp"`
	Recipient string          `json:"recipient"`
}

// AsyncDispatchQueue is a thread-safe multi-priority queue with batch draining.
type AsyncDispatchQueue struct {
	mu       sync.Mutex
	notEmpty *sync.Cond
	capacity int
	closed   bool
	waiters  atomic.Int32

	highQueue   []AsyncMessage
	normalQueue []AsyncMessage
	lowQueue    []AsyncMessage
}

// NewAsyncDispatchQueue creates an AsyncDispatchQueue with bounded capacity per priority tier.
func NewAsyncDispatchQueue(capacity int) *AsyncDispatchQueue {
	q := &AsyncDispatchQueue{
		capacity:    capacity,
		highQueue:   make([]AsyncMessage, 0),
		normalQueue: make([]AsyncMessage, 0),
		lowQueue:    make([]AsyncMessage, 0),
	}
	q.notEmpty = sync.NewCond(&q.mu)
	return q
}

// Enqueue inserts a message into the appropriate priority sub-queue.
func (q *AsyncDispatchQueue) Enqueue(ctx context.Context, msg AsyncMessage) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.closed {
		return errors.New("dispatch queue closed")
	}

	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}

	switch msg.Priority {
	case PriorityHigh:
		q.highQueue = append(q.highQueue, msg)
	case PriorityLow:
		q.lowQueue = append(q.lowQueue, msg)
	default:
		q.normalQueue = append(q.normalQueue, msg)
	}

	q.notEmpty.Signal()
	return nil
}

// DequeueBatch drains up to maxBatch messages in strict priority order (High -> Normal -> Low).
func (q *AsyncDispatchQueue) DequeueBatch(ctx context.Context, maxBatch int) ([]AsyncMessage, error) {
	if maxBatch <= 0 {
		return nil, nil
	}

	if ctx != nil {
		stopWake := context.AfterFunc(ctx, func() {
			q.mu.Lock()
			q.notEmpty.Broadcast()
			q.mu.Unlock()
		})
		defer stopWake()
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	for q.totalLen() == 0 && !q.closed {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		q.waiters.Add(1)
		q.notEmpty.Wait()
		q.waiters.Add(-1)
	}

	if q.closed && q.totalLen() == 0 {
		return nil, errors.New("dispatch queue closed")
	}

	batch := make([]AsyncMessage, 0, maxBatch)
	batch = popFromQueue(&q.highQueue, batch, maxBatch)
	batch = popFromQueue(&q.normalQueue, batch, maxBatch)
	batch = popFromQueue(&q.lowQueue, batch, maxBatch)

	return batch, nil
}

func popFromQueue(queue *[]AsyncMessage, batch []AsyncMessage, maxBatch int) []AsyncMessage {
	rem := maxBatch - len(batch)
	if rem <= 0 || len(*queue) == 0 {
		return batch
	}
	n := len(*queue)
	if n > rem {
		n = rem
	}
	batch = append(batch, (*queue)[:n]...)
	leftover := copy(*queue, (*queue)[n:])
	clear((*queue)[leftover:])
	*queue = (*queue)[:leftover]
	return batch
}

// Drain immediately extracts all remaining messages across all priority bands without blocking.
func (q *AsyncDispatchQueue) Drain() []AsyncMessage {
	q.mu.Lock()
	defer q.mu.Unlock()

	total := q.totalLen()
	res := make([]AsyncMessage, 0, total)

	res = append(res, q.highQueue...)
	res = append(res, q.normalQueue...)
	res = append(res, q.lowQueue...)

	clear(q.highQueue)
	clear(q.normalQueue)
	clear(q.lowQueue)
	q.highQueue = q.highQueue[:0]
	q.normalQueue = q.normalQueue[:0]
	q.lowQueue = q.lowQueue[:0]

	return res
}

// Len returns the current count of queued messages.
func (q *AsyncDispatchQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.totalLen()
}

func (q *AsyncDispatchQueue) totalLen() int {
	return len(q.highQueue) + len(q.normalQueue) + len(q.lowQueue)
}

// Close marks the queue as closed and wakes up any waiting consumers.
func (q *AsyncDispatchQueue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	q.closed = true
	q.notEmpty.Broadcast()
	return nil
}
