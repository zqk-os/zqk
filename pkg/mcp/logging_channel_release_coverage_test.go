package mcp

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestLogMetricsBuilderReleaseCoverage_BuildsDeliveryMetrics(t *testing.T) {
	metrics := NewLogMetricsBuilder(LogLevel("info"), "hello", map[string]any{"a": 1, "b": 2}, time.Now().Add(-time.Millisecond)).
		TransportReady(true).
		DeliveryMethod("notification").
		Success(false).
		Error("write_failed").
		Build()
	want := map[string]any{
		"level":           "info",
		"message_length":  5,
		"fields_count":    2,
		"transport_ready": true,
		"delivery_method": "notification",
		"success":         false,
		"error":           "write_failed",
	}
	for key, value := range want {
		if metrics[key] != value {
			t.Errorf("metric %s = %v, want %v", key, metrics[key], value)
		}
	}
	if d, ok := metrics["duration_ns"].(int64); !ok || d <= 0 {
		t.Errorf("duration = %v", metrics["duration_ns"])
	}
}

func TestSendLogMessageReleaseCoverage_WritesTraceDuringShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var trace bytes.Buffer
	s := &Server{shutdownCtx: ctx, traceWriter: &trace}
	s.shutdownFlag.Store(1)
	if err := s.SendLogMessage(LogLevel("warning"), "shutting down", map[string]any{"key": "value"}); err != nil {
		t.Fatalf("send during shutdown flag: %v", err)
	}
	if !strings.Contains(trace.String(), "[MCP_WARNING] shutting down") || !strings.Contains(trace.String(), `"key":"value"`) {
		t.Errorf("trace output = %q", trace.String())
	}

	trace.Reset()
	s.shutdownFlag.Store(0)
	cancel()
	if err := s.SendLogInfo("cancelled context", nil); err != nil {
		t.Fatalf("send with cancelled context: %v", err)
	}
	if !strings.Contains(trace.String(), "[MCP_INFO] cancelled context") {
		t.Errorf("trace output after cancellation = %q", trace.String())
	}

	noTrace := &Server{shutdownCtx: ctx}
	noTrace.shutdownFlag.Store(1)
	for _, send := range []func() error{
		func() error { return noTrace.SendLogDebug("debug", nil) },
		func() error { return noTrace.SendLogWarn("warn", nil) },
		func() error { return noTrace.SendLogError("error", nil) },
		func() error { return noTrace.SendProgressLog("operation", 0.5, "half") },
	} {
		if err := send(); err != nil {
			t.Errorf("send without trace writer = %v", err)
		}
	}
}
