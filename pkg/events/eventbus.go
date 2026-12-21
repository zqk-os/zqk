package events

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
)

// EventHandler is a callback invoked when an event is published to a subscribed topic.
type EventHandler func(ctx context.Context, topic string, payload any) error

// EventRecord captures an emitted event for auditing and testing.
type EventRecord struct {
	Topic     string    `json:"topic"`
	Payload   any       `json:"payload"`
	Timestamp time.Time `json:"timestamp"`
}

// EventBus defines the pub-sub contract for the event stream.
type EventBus interface {
	Publish(ctx context.Context, topic string, payload any) error
	Subscribe(topic string, handler EventHandler) func()
	SubscribeAll(handler EventHandler) func()
	History(topic string) []EventRecord
	ClearHistory()
}

type subscribedHandler struct {
	id uint64
	fn EventHandler
}

// TopicBus is an in-memory, thread-safe implementation of EventBus.
type TopicBus struct {
	mu          sync.RWMutex
	nextSubID   uint64
	handlers    map[string][]subscribedHandler
	allHandlers []subscribedHandler
	history     []EventRecord
	maxHistory  int
}

var (
	defaultBus     *TopicBus
	defaultBusOnce sync.Once
)

// GetDefaultBus returns the singleton system event bus.
func GetDefaultBus() *TopicBus {
	defaultBusOnce.Do(func() {
		defaultBus = NewTopicBus(1000)
	})
	return defaultBus
}

// NewTopicBus creates a new TopicBus with history tracking.
func NewTopicBus(maxHistory int) *TopicBus {
	if maxHistory <= 0 {
		maxHistory = 500
	}
	return &TopicBus{
		handlers:   make(map[string][]subscribedHandler),
		maxHistory: maxHistory,
	}
}

func removeSubscription(list []subscribedHandler, subID uint64) []subscribedHandler {
	for i, h := range list {
		if h.id == subID {
			copy(list[i:], list[i+1:])
			list[len(list)-1] = subscribedHandler{}
			return list[:len(list)-1]
		}
	}
	return list
}

func (b *TopicBus) subscribe(topic string, all bool, handler EventHandler) func() {
	if b == nil || handler == nil {
		return func() {}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.handlers == nil {
		b.handlers = make(map[string][]subscribedHandler)
	}

	b.nextSubID++
	subID := b.nextSubID
	entry := subscribedHandler{id: subID, fn: handler}
	if all {
		b.allHandlers = append(b.allHandlers, entry)
	} else {
		b.handlers[topic] = append(b.handlers[topic], entry)
	}

	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if all {
			b.allHandlers = removeSubscription(b.allHandlers, subID)
		} else {
			remaining := removeSubscription(b.handlers[topic], subID)
			if len(remaining) == 0 {
				delete(b.handlers, topic)
			} else {
				b.handlers[topic] = remaining
			}
		}
	}
}

// Subscribe registers a handler for a specific topic.
// Returns an idempotent unsubscribe function.
func (b *TopicBus) Subscribe(topic string, handler EventHandler) func() {
	return b.subscribe(topic, false, handler)
}

// SubscribeAll registers a handler that receives all topics.
// Returns an idempotent unsubscribe function.
func (b *TopicBus) SubscribeAll(handler EventHandler) func() {
	return b.subscribe("", true, handler)
}

// Publish emits a payload to all subscribers of the topic and records it in history.
func (b *TopicBus) Publish(ctx context.Context, topic string, payload any) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	maxHist := b.maxHistory
	if maxHist <= 0 {
		maxHist = 500
	}
	rec := EventRecord{
		Topic:     topic,
		Payload:   payload,
		Timestamp: time.Now().UTC(),
	}
	b.history = append(b.history, rec)
	if len(b.history) > maxHist {
		excess := len(b.history) - maxHist
		copy(b.history, b.history[excess:])
		clear(b.history[maxHist:])
		b.history = b.history[:maxHist]
	}

	// Copy handlers to execute outside write lock
	var targetHandlers []EventHandler
	if topicHandlers, ok := b.handlers[topic]; ok {
		for _, h := range topicHandlers {
			if h.fn != nil {
				targetHandlers = append(targetHandlers, h.fn)
			}
		}
	}
	for _, h := range b.allHandlers {
		if h.fn != nil {
			targetHandlers = append(targetHandlers, h.fn)
		}
	}
	b.mu.Unlock()

	for _, handler := range targetHandlers {
		if err := handler(ctx, topic, payload); err != nil {
			return err
		}
	}
	return nil
}

// History returns a copy of past events, optionally filtered by topic.
func (b *TopicBus) History(topic string) []EventRecord {
	if b == nil {
		return nil
	}
	return concurrency.WithRLocked(&b.mu, func() []EventRecord {

		if topic == "" {
			out := make([]EventRecord, len(b.history))
			copy(out, b.history)
			return out
		}

		var filtered []EventRecord
		for _, rec := range b.history {
			if rec.Topic == topic {
				filtered = append(filtered, rec)
			}
		}
		return filtered
	})
}

// ClearHistory resets the recorded events.
func (b *TopicBus) ClearHistory() {
	if b == nil {
		return
	}
	concurrency.DoLocked(&b.mu, func() {
		b.history = nil
	})
}
