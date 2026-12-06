package events

import (
	"context"
	"sync"
	"time"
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
			return append(list[:i], list[i+1:]...)
		}
	}
	return list
}

func (b *TopicBus) addSubscription(handler EventHandler, attach func(subscribedHandler), detach func(uint64)) func() {
	b.mu.Lock()
	b.nextSubID++
	subID := b.nextSubID
	attach(subscribedHandler{id: subID, fn: handler})
	b.mu.Unlock()

	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		detach(subID)
	}
}

// Subscribe registers a handler for a specific topic.
// Returns an idempotent unsubscribe function.
func (b *TopicBus) Subscribe(topic string, handler EventHandler) func() {
	return b.addSubscription(
		handler,
		func(entry subscribedHandler) { b.handlers[topic] = append(b.handlers[topic], entry) },
		func(subID uint64) { b.handlers[topic] = removeSubscription(b.handlers[topic], subID) },
	)
}

// SubscribeAll registers a handler that receives all topics.
// Returns an idempotent unsubscribe function.
func (b *TopicBus) SubscribeAll(handler EventHandler) func() {
	return b.addSubscription(
		handler,
		func(entry subscribedHandler) { b.allHandlers = append(b.allHandlers, entry) },
		func(subID uint64) { b.allHandlers = removeSubscription(b.allHandlers, subID) },
	)
}

// Publish emits a payload to all subscribers of the topic and records it in history.
func (b *TopicBus) Publish(ctx context.Context, topic string, payload any) error {
	b.mu.Lock()
	rec := EventRecord{
		Topic:     topic,
		Payload:   payload,
		Timestamp: time.Now().UTC(),
	}
	b.history = append(b.history, rec)
	if len(b.history) > b.maxHistory {
		b.history = b.history[len(b.history)-b.maxHistory:]
	}

	// Copy handlers to execute outside write lock
	var targetHandlers []EventHandler
	if topicHandlers, ok := b.handlers[topic]; ok {
		for _, h := range topicHandlers {
			targetHandlers = append(targetHandlers, h.fn)
		}
	}
	for _, h := range b.allHandlers {
		targetHandlers = append(targetHandlers, h.fn)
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
	b.mu.RLock()
	defer b.mu.RUnlock()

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
}

// ClearHistory resets the recorded events.
func (b *TopicBus) ClearHistory() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.history = nil
}
