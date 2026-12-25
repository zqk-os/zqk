package mcp

import (
	"bufio"
	"encoding/json"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func (s *Server) isNotificationShutdownActive() bool {
	if s.shutdownFlag.Load() == 1 {
		return true
	}
	select {
	case <-s.shutdownCtx.Done():
		return true
	default:
		return false
	}
}

func (s *Server) getTransportFallback() (*bufio.Writer, *MessageFormat) {
	var writer *bufio.Writer
	var format *MessageFormat
	withWave4SystemRLock(&s.transportMu, LockNameMcpServerGetTransportFallback, func() {
		writer = s.transportWriter
		format = s.transportFormat
	})
	return writer, format
}

func notificationLogLevel(priority string) string {
	switch priority {
	case "critical", "error":
		return "error"
	case "high", "warning", "warn":
		return "warning"
	case "low", "debug":
		return "debug"
	default:
		return "info"
	}
}

func notificationQueuePriority(messageType, priority string) string {
	if priority == "high" || priority == "critical" {
		return priority
	}
	if messageType == "error" || messageType == "critical" {
		return "high"
	}
	return "normal"
}

func (s *Server) resolveNotificationTransport(clientID string) (*bufio.Writer, *MessageFormat, bool) {
	if s.isNotificationShutdownActive() {
		return nil, nil, false
	}

	var writer *bufio.Writer
	var format *MessageFormat
	if clientID != emptyValue {
		if client, exists := s.findClientByID(clientID); exists {
			writer = client.Writer
			format = client.Format
		}
	}

	if writer == nil || format == nil {
		writer, format = s.getTransportFallback()
	}
	if writer == nil || format == nil {
		return nil, nil, false
	}
	return writer, format, true
}

func (s *Server) enqueueNotificationPayload(clientID string, data []byte, format *MessageFormat, messageType, priority string) {
	if s.isNotificationShutdownActive() {
		return
	}

	msgPriority := notificationQueuePriority(messageType, priority)

	if clientID != emptyValue {
		if client, exists := s.findClientByID(clientID); exists && client.Queue != nil {
			if s.isNotificationShutdownActive() {
				return
			}
			if !client.Queue.Enqueue(data, format, msgPriority, nil) {
				// Message dropped due to full queue (expected backpressure).
				return
			}
			return
		}
	}

	if s.isNotificationShutdownActive() {
		return
	}

	defaultQueue := s.findClientQueue()
	if s.isNotificationShutdownActive() {
		return
	}
	if defaultQueue != nil {
		if !defaultQueue.Enqueue(data, format, msgPriority, nil) {
			// Message dropped due to full queue (expected backpressure).
			return
		}
		return
	}

	// Never fall back to direct write to avoid interleaving with response writes.
	s.traceLogf("[MCP_DEBUG] Message queue unavailable for notification, message dropped (non-critical)")
}

func (s *Server) SendMessageToClient(message, messageType, priority string) error {
	return s.SendMessageToClientByID("", message, messageType, priority)
}

func (s *Server) SendMessageToClientByID(clientID, message, messageType, priority string) error {
	if s.isNotificationShutdownActive() {
		return nil
	}

	// Record server-sent notification event using context object
	eventCtx := s.getClientEventContext()
	if clientID == emptyValue {
		clientID = eventCtx.GetClientID()
	}
	if clientID != emptyValue {
		eventCtx.RecordEventWithClientID("notification_sent", clientID, map[string]any{
			"message_type":           messageType,
			objects.FieldKeyPriority: priority,
			"message_len":            len(message),
		})
	}

	if s.eventEmitter != nil {
		s.eventEmitter.Emit(&Event{
			Type:      EventTypeActionRequired,
			Timestamp: time.Now(),
			Message:   message,
			Fields: map[string]any{
				"message_type": messageType,
			},
			Priority: priority,
			Severity: "info",
		})
	}

	// Gate server-initiated transport notifications until the MCP handshake completes.
	if !s.canSendNotifications() {
		return nil
	}

	_, format, ok := s.resolveNotificationTransport(clientID)
	if !ok {
		return nil
	}

	notification := map[string]any{
		jsonrpcFieldJSONRPC: JSONRPCVersion,
		jsonrpcFieldMethod:  notificationMethodMessage,
		jsonrpcFieldParams: map[string]any{
			"level":  notificationLogLevel(priority),
			"logger": GetBrandPrefix(),
			"data": map[string]any{
				"message":                message,
				"message_type":           messageType,
				objects.FieldKeyPriority: priority,
				"timestamp":              zqktime.NowRFC3339UTC(),
			},
		},
	}

	data, err := json.Marshal(notification)
	if err != nil {
		return errfmt.Newf("failed to marshal notification").Wrap(err)
	}

	s.enqueueNotificationPayload(clientID, data, format, messageType, priority)
	return nil
}

// canSendNotifications checks if server-initiated notifications can be sent.
// Per MCP spec, notifications require both initialize to have succeeded AND
// notifications/initialized to have been received, plus an active transport or client.
func (s *Server) canSendNotifications() bool {
	if s == nil || !s.initialized.Load() || !s.clientInitialized.Load() {
		return false
	}
	var ready bool
	withWave4SystemRLock(&s.transportMu, LockNameMcpServerIsTransportReady, func() {
		ready = s.transportWriter != nil && s.transportFormat != nil
	})
	if ready {
		return true
	}
	var hasClients bool
	s.withClientsReadLock(func() bool {
		hasClients = len(s.clients) > 0
		return true
	})
	return hasClients
}

// getQueueConfig returns the queue configuration from config or defaults
func (s *Server) getQueueConfig() QueueConfig {
	cfg := s.GetConfig()
	if cfg == nil {
		return DefaultQueueConfig()
	}

	config := DefaultQueueConfig()

	// Load from config file if provided
	if cfg.MCPServer.MessageQueue.MaxQueueSize > 0 {
		config.MaxQueueSize = cfg.MCPServer.MessageQueue.MaxQueueSize
	}
	config.DropWhenFull = cfg.MCPServer.MessageQueue.DropWhenFull
	// If not set in config, use default (true)
	if !cfg.MCPServer.MessageQueue.DropWhenFull && cfg.MCPServer.MessageQueue.MaxQueueSize == 0 {
		// Only use default if nothing was configured
		config.DropWhenFull = true
	}

	if cfg.MCPServer.MessageQueue.FlushInterval != emptyValue {
		if interval, err := time.ParseDuration(cfg.MCPServer.MessageQueue.FlushInterval); err == nil {
			config.FlushInterval = interval
		}
	}

	if cfg.MCPServer.MessageQueue.WriteTimeout != emptyValue {
		if timeout, err := time.ParseDuration(cfg.MCPServer.MessageQueue.WriteTimeout); err == nil {
			config.WriteTimeout = timeout
		}
	}

	return config
}

// BroadcastNotification broadcasts a JSON-RPC notification to all connected clients.
// It uses non-blocking enqueue on each client's message queue to prevent slow clients
// from blocking the server or other clients.
// Returns the number of clients to which the notification was successfully dispatched.
func (s *Server) BroadcastNotification(method string, params any) int {
	if s == nil || s.shutdownFlag.Load() == 1 {
		return 0
	}
	select {
	case <-s.shutdownCtx.Done():
		return 0
	default:
	}

	// Gate all server-initiated notifications until MCP handshake completes
	// (initialize answered AND notifications/initialized received).
	if !s.canSendNotifications() {
		return 0
	}

	notification := map[string]any{
		jsonrpcFieldJSONRPC: JSONRPCVersion,
		jsonrpcFieldMethod:  method,
		jsonrpcFieldParams:  params,
	}

	data, err := json.Marshal(notification)
	if err != nil {
		return 0
	}

	sent := 0

	// 1. Broadcast to all active multi-client connections
	s.withClientsReadLock(func() bool {
		for _, client := range s.clients {
			if client != nil && client.Queue != nil && client.Format != nil {
				if client.Queue.Enqueue(data, client.Format, "high", nil) {
					sent++
				}
			}
		}
		return true
	})

	// 2. If no multi-client recipients or stdio transport is active, deliver to transportWriter
	if sent == 0 {
		writer, format := s.getTransportFallback()
		if writer != nil && format != nil {
			q := s.queueForWriter(writer, format)
			if q != nil && q.Enqueue(data, format, "high", nil) {
				sent++
			} else {
				transport := NewDefaultTransport()
				if err := transport.WriteMessage(writer, data, format); err == nil {
					sent++
				}
			}
		}
	}

	return sent
}

// BroadcastMessage sends a notifications/message JSON-RPC notification to all connected clients.
func (s *Server) BroadcastMessage(message, messageType, priority string) int {
	params := map[string]any{
		"message":                message,
		"message_type":           messageType,
		objects.FieldKeyPriority: priority,
		"timestamp":              zqktime.NowRFC3339UTC(),
	}
	return s.BroadcastNotification(notificationMethodMessage, params)
}
