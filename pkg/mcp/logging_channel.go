package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// LogLevel represents the severity level of a log message
type LogLevel string

const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
)

// Log delivery method constants
const (
	logDeliveryMethodTraceFile         = "trace_file"
	logDeliveryMethodTraceFileFallback = "trace_file_fallback"
	logDeliveryMethodMCPProtocol       = "mcp_protocol"
	logDeliveryMethodQueue             = "queue"
	logDeliveryMethodNone              = "none"
)

// Log error type constants
const (
	logErrorTypeMarshalFailed    = "marshal_failed"
	logErrorTypeWriteFailed      = "write_failed"
	logErrorTypeTimeout          = "timeout"
	logErrorTypeQueueFull        = "queue_full"
	logErrorTypeQueueUnavailable = "queue_unavailable"
)

// LogMetricsBuilder provides a fluent API for building log message metrics
type LogMetricsBuilder struct {
	metrics map[string]any
}

// NewLogMetricsBuilder creates a new log metrics builder with common fields
func NewLogMetricsBuilder(level LogLevel, message string, fields map[string]any, startTime time.Time) *LogMetricsBuilder {
	return &LogMetricsBuilder{
		metrics: map[string]any{
			"level":          string(level),
			"message_length": len(message),
			"fields_count":   len(fields),
			"duration_ns":    time.Since(startTime).Nanoseconds(),
		},
	}
}

// TransportReady sets whether transport was ready
func (b *LogMetricsBuilder) TransportReady(ready bool) *LogMetricsBuilder {
	b.metrics["transport_ready"] = ready
	return b
}

// DeliveryMethod sets the delivery method
func (b *LogMetricsBuilder) DeliveryMethod(method string) *LogMetricsBuilder {
	b.metrics["delivery_method"] = method
	return b
}

// Success sets whether delivery succeeded
func (b *LogMetricsBuilder) Success(success bool) *LogMetricsBuilder {
	b.metrics["success"] = success
	return b
}

// Error sets the error type
func (b *LogMetricsBuilder) Error(errorType string) *LogMetricsBuilder {
	b.metrics["error"] = errorType
	return b
}

// Build returns the built metrics map
func (b *LogMetricsBuilder) Build() map[string]any {
	return b.metrics
}

func formatTraceLogMessage(level LogLevel, message string, fields map[string]any) string {
	formattedMessage := fmt.Sprintf("[MCP_%s] %s", strings.ToUpper(string(level)), message)
	if len(fields) > 0 {
		fieldsJSON, err := json.Marshal(fields)
		if err != nil {
			logging.LogSwallowedError(err)
		} else {
			formattedMessage += fmt.Sprintf(" %s", string(fieldsJSON))
		}
	}
	return formattedMessage
}

func (s *Server) writeLogToTraceWriter(level LogLevel, message string, fields map[string]any) {
	if traceWriter := s.getTraceWriter(); traceWriter != nil {
		writeTraceMessage(traceWriter, formatTraceLogMessage(level, message, fields))
	}
}

func (s *Server) isShutdownOrdered() bool {
	if s.shutdownFlag.Load() == 1 {
		return true
	}
	if s.shutdownCtx == nil {
		return false
	}
	select {
	case <-s.shutdownCtx.Done():
		return true
	default:
		return false
	}
}

func (s *Server) getTransportSnapshot() (format *MessageFormat, transportReady bool) {
	runInRLockLogged(&s.transportMu, LockNameMcpLoggingGetTransport, func() {
		format = s.transportFormat
		transportReady = s.transportWriter != nil && format != nil
	})
	return format, transportReady
}

func logPriorityForLevel(level LogLevel) string {
	switch level {
	case LogLevelError:
		return "high"
	case LogLevelWarn:
		return "normal"
	case LogLevelInfo, LogLevelDebug:
		return "low"
	default:
		return "normal"
	}
}

func (s *Server) recordQueueFallback(level LogLevel, message string, fields map[string]any, startTime time.Time, tracePrefix, reason, errType string, isWarn bool) {
	if s.getTraceWriter() != nil {
		logger := logging.GetLoggerFromProfile(DefaultLoggingProfile)
		var entry *logging.FluentEntry
		if isWarn {
			entry = logging.Fluent(logger).Warn(fmt.Sprintf("%s: %s", tracePrefix, message))
		} else {
			entry = logging.Fluent(logger).Debug(fmt.Sprintf("%s: %s", tracePrefix, message))
		}
		entry = entry.
			EmitComponent("mcp_server").
			TraceMarker().
			MCPLogLevel(string(level)).
			Reason(reason)
		for k, v := range fields {
			entry = entry.String(k, fmt.Sprintf("%v", v))
		}
		entry.Log()
	}
	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("log_message", NewLogMetricsBuilder(level, message, fields, startTime).
		TransportReady(true).
		DeliveryMethod(logDeliveryMethodTraceFileFallback).
		Success(false).
		Error(errType).
		Build())
}

func (s *Server) enqueueLogNotification(queue *MessageQueue, data []byte, format *MessageFormat, level LogLevel, message string, fields map[string]any, startTime time.Time) {
	priority := logPriorityForLevel(level)
	dropped := !queue.Enqueue(data, format, priority, nil)
	if dropped {
		s.recordQueueFallback(level, message, fields, startTime, "Message queue full, falling back to file log", "message_queue_full", logErrorTypeQueueFull, true)
		if s.mcpMetrics != nil {
			s.mcpMetrics.RecordLogMessage(true)
		}
		return
	}
	eventCtx := s.getClientEventContext()
	eventCtx.RecordEvent("log_message", NewLogMetricsBuilder(level, message, fields, startTime).
		TransportReady(true).
		DeliveryMethod(logDeliveryMethodQueue).
		Success(true).
		Build())
	if s.mcpMetrics != nil {
		s.mcpMetrics.RecordLogMessage(false)
	}
}

// SendLogMessage sends a log message via the MCP logging channel
// This routes logs through the MCP protocol instead of stdout/stderr
// The client can display these logs in its UI
func (s *Server) SendLogMessage(level LogLevel, message string, fields map[string]any) error {
	fields = zqkenv.SanitizeFields(fields)
	// GUARD 0: Check shutdown BEFORE any other work, including time.Now() and lock acquisitions
	if s.isShutdownOrdered() {
		s.writeLogToTraceWriter(level, message, fields)
		return nil
	}

	startTime := time.Now()

	// Check shutdown again before acquiring transportMu
	if s.isShutdownOrdered() {
		s.writeLogToTraceWriter(level, message, fields)
		return nil
	}

	format, transportReady := s.getTransportSnapshot()
	if !transportReady || !s.canSendNotifications() {
		// Transport not ready or MCP handshake incomplete - fallback to trace file so logs aren't lost
		s.writeLogToTraceWriter(level, message, fields)
		eventCtx := s.getClientEventContext()
		eventCtx.RecordEvent("log_message", NewLogMetricsBuilder(level, message, fields, startTime).
			TransportReady(false).
			DeliveryMethod(logDeliveryMethodTraceFile).
			Success(true).
			Build())
		return nil
	}

	params := map[string]any{
		"level":   string(level),
		"message": message,
	}
	if len(fields) > 0 {
		params["data"] = fields
	}
	notification := map[string]any{
		jsonrpcFieldJSONRPC: JSONRPCVersion,
		jsonrpcFieldMethod:  notificationMethodLogMessage,
		jsonrpcFieldParams:  params,
	}

	data, err := json.Marshal(notification)
	if err != nil {
		eventCtx := s.getClientEventContext()
		eventCtx.RecordEvent("log_message", NewLogMetricsBuilder(level, message, fields, startTime).
			TransportReady(true).
			DeliveryMethod(logDeliveryMethodNone).
			Success(false).
			Error(logErrorTypeMarshalFailed).
			Build())
		return errfmt.Newf("failed to marshal log notification").Wrap(err)
	}

	// CRITICAL: Final shutdown check right before calling findClientQueue()
	if s.isShutdownOrdered() {
		s.writeLogToTraceWriter(level, message, fields)
		return nil
	}

	if queue := s.findClientQueue(); queue != nil {
		s.enqueueLogNotification(queue, data, format, level, message, fields, startTime)
		return nil
	}

	// CRITICAL: Never fall back to direct write - this causes interleaving with response writes.
	// If queue is not available, drop the message and log to trace file only.
	s.recordQueueFallback(level, message, fields, startTime, "Message queue unavailable, logging to trace file only", "message_queue_unavailable", logErrorTypeQueueUnavailable, false)
	return nil
}

// SendLogDebug sends a debug log message
func (s *Server) SendLogDebug(message string, fields map[string]any) error {
	return s.SendLogMessage(LogLevelDebug, message, fields)
}

// SendLogInfo sends an info log message
func (s *Server) SendLogInfo(message string, fields map[string]any) error {
	return s.SendLogMessage(LogLevelInfo, message, fields)
}

// SendLogWarn sends a warning log message
func (s *Server) SendLogWarn(message string, fields map[string]any) error {
	return s.SendLogMessage(LogLevelWarn, message, fields)
}

// SendLogError sends an error log message
func (s *Server) SendLogError(message string, fields map[string]any) error {
	return s.SendLogMessage(LogLevelError, message, fields)
}

// SendProgressLog sends a progress update via logging channel
// Useful for long-running operations
func (s *Server) SendProgressLog(operation string, progress float64, message string) error {
	fields := map[string]any{
		objects.FieldKeyOperation: operation,
		"progress":                progress,
	}
	return s.SendLogInfo(message, fields)
}
