package telemetry

import (
	"sync"
	"sync/atomic"

	"github.com/vviveksharma/shardrelay/internal/logger"
)

// Publisher is the non-blocking sink used by request handlers.
type Publisher interface {
	// Publish enqueues an event. It returns false when the event was dropped
	// because the buffer was full.
	Publish(event AuditEvent) bool
	// Dropped returns the number of events dropped so far.
	Dropped() uint64
}

// AuditQueue is the bounded in-memory audit-queue abstraction: producers call
// Publish without ever blocking, and the batch consumer reads from Channel.
type AuditQueue struct {
	ch      chan AuditEvent
	cap     int
	dropped atomic.Uint64
	log     *logger.Logger
	once    sync.Once
}

// NewAuditQueue creates a bounded queue. A non-positive capacity falls back to
// DefaultQueueCapacity.
func NewAuditQueue(capacity int, log *logger.Logger) *AuditQueue {
	if capacity <= 0 {
		capacity = DefaultQueueCapacity
	}
	return &AuditQueue{
		ch:  make(chan AuditEvent, capacity),
		cap: capacity,
		log: logger.OrNop(log),
	}
}

// Publish never blocks: if the buffer is full the event is dropped and counted.
func (q *AuditQueue) Publish(event AuditEvent) bool {
	select {
	case q.ch <- event:
		return true
	default:
		n := q.dropped.Add(1)
		q.log.Warn("telemetry: audit queue full; dropping event",
			"request_id", event.RequestID,
			"capacity", q.cap,
			"dropped_total", n,
		)
		return false
	}
}

// Channel returns the receive side consumed by the batch consumer.
func (q *AuditQueue) Channel() <-chan AuditEvent {
	return q.ch
}

// Dropped returns the number of events dropped because the queue was full.
func (q *AuditQueue) Dropped() uint64 {
	return q.dropped.Load()
}

// Close closes the underlying channel; safe to call more than once.
func (q *AuditQueue) Close() {
	q.once.Do(func() { close(q.ch) })
}

// DefaultQueueCapacity is large enough to absorb short bursts without stalling.
const DefaultQueueCapacity = 4096
