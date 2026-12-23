package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// NotificationSentinel is a special error type that indicates a notification
// was processed and no response should be sent
type NotificationSentinel struct{}

func (n *NotificationSentinel) Error() string {
	return "notification processed (no response)"
}

// EventsSubscribeParams represents parameters for events/subscribe
type EventsSubscribeParams struct {
	EventTypes []string `json:"eventTypes"`         // Event types to subscribe to (empty = all)
	ClientID   string   `json:"clientId,omitempty"` // Optional client identifier
}

// EventsSubscribeResult represents the result of subscribing to events
type EventsSubscribeResult struct {
	SubscriptionID string   `json:"subscriptionId"`
	EventTypes     []string `json:"eventTypes"`
}

// handleEventsSubscribe handles the events/subscribe method
func (s *Server) handleEventsSubscribe(ctx context.Context, _ string, params json.RawMessage) (any, error) {
	var subscribeParams EventsSubscribeParams
	if err := json.Unmarshal(params, &subscribeParams); err != nil {
		return nil, &JSONRPCError{
			Code:    InvalidParams,
			Message: "Invalid parameters",
		}
	}

	eventCtx := s.getClientEventContext()
	eventTypeStrings := append(make([]string, 0, len(subscribeParams.EventTypes)), subscribeParams.EventTypes...)
	eventCtx.RecordEvent("events_subscribe", map[string]any{
		"event_types": eventTypeStrings,
	})

	eventTypes := expandSubscribeEventTypes(subscribeParams.EventTypes)
	clientID, connClientID := s.resolveSubscriptionClientIDs(ctx, subscribeParams.ClientID)
	subscriptionID := fmt.Sprintf("sub_%d", time.Now().UnixNano())
	if clientID != emptyValue {
		subscriptionID = fmt.Sprintf("%s_%s", clientID, subscriptionID)
	}

	// Create write function that serializes through this connection's message queue.
	// Direct writes to transportWriter race bufio.Writer with RPC responses (IDE hang).
	bindWriter := s.resolveEventSubscriberWriter(clientID, connClientID)
	writeFunc := s.makeEventSubscriberWriteFunc(clientID, connClientID, bindWriter)

	// IDE seats (IDE proxy) stay subscribed across long idle Composer turns.
	// Short idle made "live MCP" look permanently broken. TRACK: core-backlog.
	maxIdle := 5 * time.Minute
	if subscribeParams.ClientID == ideProxySubscriberClientID {
		maxIdle = 24 * time.Hour
	} else if len(eventTypes) == 1 && eventTypes[0] == EventTypeActionRequired {
		maxIdle = 24 * time.Hour
	}
	subscriber := NewMCPEventSubscriber(
		subscriptionID,
		eventTypes,
		writeFunc,
		maxIdle,
	)

	if s.eventEmitter != nil {
		s.eventEmitter.Subscribe(subscriber)
	}
	// Bind to connection Writer so disconnect Unsubscribes (honest mcp_subscribers).
	s.trackWriterSubscription(bindWriter, subscriptionID)

	return EventsSubscribeResult{
		SubscriptionID: subscriptionID,
		EventTypes:     subscribeParams.EventTypes,
	}, nil
}

func expandSubscribeEventTypes(rawTypes []string) []EventType {
	eventTypes := make([]EventType, 0, len(rawTypes))
	for _, et := range rawTypes {
		eventTypes = append(eventTypes, EventType(et))
		switch et {
		case string(EventTypeTaskWaker):
			eventTypes = append(eventTypes, EventTypeTaskWakerDot)
		case string(EventTypeTaskWakerDot):
			eventTypes = append(eventTypes, EventTypeTaskWaker)
		case string(EventTypeLifecycleEvent):
			eventTypes = append(eventTypes, EventTypeLifecycleEventUnderscore)
		case string(EventTypeLifecycleEventUnderscore):
			eventTypes = append(eventTypes, EventTypeLifecycleEvent)
		}
	}
	if len(eventTypes) == 0 {
		return []EventType{
			EventTypeLogDebug, EventTypeLogInfo, EventTypeLogWarn, EventTypeLogError,
			EventTypePermissionDenied, EventTypePermissionGranted,
			EventTypeToolStarted, EventTypeToolCompleted, EventTypeToolFailed,
			EventTypeSystemWarning, EventTypeSystemError,
			EventTypePromptAvailable, EventTypeActionRequired,
			EventTypeTaskWaker, EventTypeTaskWakerDot,
			EventTypeLifecycleEvent, EventTypeLifecycleEventUnderscore,
		}
	}
	return eventTypes
}

func (s *Server) resolveSubscriptionClientIDs(ctx context.Context, paramClientID string) (string, string) {
	var connClientID string
	if cs := getMCPConnectionState(ctx); cs != nil {
		connClientID = cs.getClientID()
	}
	if paramClientID != emptyValue {
		return paramClientID, connClientID
	}
	if connClientID != emptyValue {
		return connClientID, connClientID
	}
	var serverClientID string
	_ = concurrency.RunInRLockWithLogger(
		&s.clientIDMu, LockNameMcpServerEventsClientId, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			serverClientID = s.clientID
			return nil
		},
	)
	return serverClientID, connClientID
}

func (s *Server) lookupEventSubscriberClient(clientID, connClientID string) (*MessageQueue, *MessageFormat, *bufio.Writer) {
	var queue *MessageQueue
	var format *MessageFormat
	var writer *bufio.Writer
	_ = concurrency.RunInRLockWithLogger(
		&s.clientsMu, LockNameMcpServerEventsTransport, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			for _, candidate := range []string{clientID, connClientID} {
				if candidate == emptyValue {
					continue
				}
				if client, ok := s.clients[candidate]; ok && client != nil {
					queue = client.Queue
					format = client.Format
					writer = client.Writer
					return nil
				}
			}
			return nil
		},
	)
	return queue, format, writer
}

func (s *Server) resolveEventSubscriberWriter(clientID, connClientID string) *bufio.Writer {
	_, _, bindWriter := s.lookupEventSubscriberClient(clientID, connClientID)
	if bindWriter != nil {
		return bindWriter
	}
	_ = concurrency.RunInRLockWithLogger(
		&s.transportMu, LockNameMcpServerEventsTransport, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			bindWriter = s.transportWriter
			return nil
		},
	)
	return bindWriter
}

func (s *Server) makeEventSubscriberWriteFunc(clientID, connClientID string, bindWriter *bufio.Writer) func([]byte) error {
	return func(data []byte) error {
		queue, format, writer := s.lookupEventSubscriberClient(clientID, connClientID)
		if format == nil {
			format = &MessageFormat{IsRawJSON: true}
		}
		if queue != nil && queue.IsActive() && queue.Enqueue(data, format, "normal", nil) {
			return nil
		}
		if writer == nil {
			writer = bindWriter
		}
		if writer != nil {
			if q := s.queueForWriter(writer, format); q != nil && q.Enqueue(data, format, "normal", nil) {
				return nil
			}
		}
		_ = concurrency.RunInRLockWithLogger(
			&s.transportMu, LockNameMcpServerEventsTransport, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
			func() error {
				writer = s.transportWriter
				if s.transportFormat != nil {
					format = s.transportFormat
				}
				return nil
			},
		)
		if writer == nil || format == nil {
			return errfmt.Errorf("transport not available")
		}
		if q := s.getWriterQueue(writer); q != nil && q.Enqueue(data, format, "normal", nil) {
			return nil
		}
		return NewDefaultTransport().WriteMessage(writer, data, format)
	}
}

// handleEventsUnsubscribe handles the events/unsubscribe method
func (s *Server) handleEventsUnsubscribe(_ context.Context, _ string, params json.RawMessage) (any, error) {
	var unsubscribeParams struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	if err := json.Unmarshal(params, &unsubscribeParams); err != nil {
		return nil, &JSONRPCError{
			Code:    InvalidParams,
			Message: "Invalid parameters",
		}
	}

	// Record event using context object
	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("events_unsubscribe", map[string]any{
		"subscription_id": unsubscribeParams.SubscriptionID,
	})

	if s.eventEmitter != nil {
		s.eventEmitter.Unsubscribe(unsubscribeParams.SubscriptionID)
	}
	s.forgetWriterSubscription(unsubscribeParams.SubscriptionID)

	return map[string]any{
		"message": "Unsubscribed successfully",
	}, nil
}

// handleEventsList handles the events/list method
func (s *Server) handleEventsList(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	// Record event using context object
	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("events_list", map[string]any{})

	// Return available event types
	eventTypes := []string{
		string(EventTypeLogDebug),
		string(EventTypeLogInfo),
		string(EventTypeLogWarn),
		string(EventTypeLogError),
		string(EventTypePermissionDenied),
		string(EventTypePermissionGranted),
		string(EventTypeUserDeactivated),
		string(EventTypeUserActivated),
		string(EventTypeToolStarted),
		string(EventTypeToolCompleted),
		string(EventTypeToolFailed),
		string(EventTypeSystemWarning),
		string(EventTypeSystemError),
		string(EventTypePromptAvailable),
		string(EventTypeActionRequired),
		string(EventTypeTaskWaker),
		string(EventTypeLifecycleEvent),
	}

	subscriberCount := 0
	if s.eventEmitter != nil {
		subscriberCount = s.eventEmitter.GetSubscriberCount()
	}

	return map[string]any{
		"eventTypes":      eventTypes,
		"subscriberCount": subscriberCount,
	}, nil
}

// handleNotificationEvent handles inbound notifications/event (mesh IPC / PublishDaemonEvent).
// Re-broadcasts to EventEmitter subscribers; returns NotificationSentinel (no JSON-RPC response).
func (s *Server) handleNotificationEvent(_ context.Context, _ string, params json.RawMessage) (any, error) {
	if len(params) > 0 && s.eventEmitter != nil {
		var payload map[string]any
		if err := json.Unmarshal(params, &payload); err != nil {
			s.traceLogf("[MCP_WARN] notifications/event: invalid params: %v", err)
			return nil, &NotificationSentinel{}
		}
		// PublishDaemonEvent sends type/message/fields at top level; MCPEventSubscriber
		// outbound wraps as {event: ...}. Accept both.
		if inner, ok := payload["event"].(map[string]any); ok {
			payload = inner
		}
		_ = NewEventEmitterAdapter(s.eventEmitter).Emit(payload)
		s.traceLogf("[MCP_DEBUG] notifications/event: emitted to EventEmitter subscribers")
	}
	return nil, &NotificationSentinel{}
}

// handleNotificationMessage handles inbound notifications/message.
// Returns NotificationSentinel (no JSON-RPC response).
func (s *Server) handleNotificationMessage(_ context.Context, _ string, _ json.RawMessage) (any, error) {
	return nil, &NotificationSentinel{}
}
