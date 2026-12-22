package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/testkit"
)

// threadSafeBuffer protects a bytes.Buffer for concurrent writes/reads under -race.
type threadSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *threadSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *threadSafeBuffer) Lines() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw := strings.TrimSpace(b.buf.String())
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

// TestIssue2863_NoNotificationsBeforeHandshakeOnStdio verifies that:
//  1. Sending initialize on stdio returns the initialize JSON-RPC response as the
//     VERY FIRST stdout line (zero notifications before initialize reply).
//  2. Zero server-initiated notifications are emitted between initialize reply and
//     notifications/initialized.
//  3. Live notifications ARE delivered once notifications/initialized is received.
func TestIssue2863_NoNotificationsBeforeHandshakeOnStdio(t *testing.T) {
	dir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(dir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	// Pre-populate WAL with historical events (days old) including duplicate bursts.
	oldTs := time.Now().Add(-5 * 24 * time.Hour)
	for i := 0; i < 30; i++ {
		if err := wal.Append(&lifecycle.LifecycleEvent{
			ID:        "BLI-historical-dup",
			Kind:      "backlog_item",
			EventType: lifecycle.EventTypeReferenceLinked,
			Ts:        oldTs,
		}); err != nil {
			t.Fatalf("Append historical: %v", err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync historical: %v", err)
	}

	server := NewServer()
	defer server.shutdownCancel()

	registry := lifecycle.NewJobWakerRegistry()
	streamer := NewWakerEventStreamer(server,
		WithJobWakerRegistry(registry),
		WithWAL(wal),
		WithPollInterval(10*time.Millisecond),
		WithDedupWindow(500*time.Millisecond),
	)
	if err := streamer.Start(context.Background()); err != nil {
		t.Fatalf("streamer.Start: %v", err)
	}
	defer streamer.Stop()

	stdout := &threadSafeBuffer{}
	writer := bufio.NewWriter(stdout)
	format := &MessageFormat{IsRawJSON: true}
	mp := NewMessageProcessor(server, server.setupHandlers(), NewDefaultTransport())
	opTracker := NewOperationTracker()
	ctx := context.Background()

	// Dispatch live events BEFORE initialize arrives.
	registry.Dispatch(&lifecycle.LifecycleEvent{
		ID:        "BLI-pre-init",
		Kind:      "backlog_item",
		EventType: lifecycle.EventTypeSchedulerCallback,
		ToStatus:  "running",
		Ts:        time.Now(),
	})

	// 1. Send initialize request (authenticated via capabilities.account_id).
	initReq := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{"account_id":"test-agent"},"clientInfo":{"name":"probe","version":"0"}}}`)
	if err := mp.ProcessMessage(ctx, initReq, format, writer, ctx, opTracker); err != nil {
		t.Fatalf("ProcessMessage(initialize): %v", err)
	}

	// Wait for the initialize response line to flush through the message queue.
	var lines []string
	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		lines = stdout.Lines()
		return len(lines) > 0
	})

	// First stdout line MUST be the initialize response (id == 1), NOT a notification.
	var firstMsg map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &firstMsg); err != nil {
		t.Fatalf("unmarshal first stdout line: %v (raw=%s)", err, lines[0])
	}
	if firstMsg["id"] != float64(1) {
		t.Fatalf("expected first stdout line to be initialize response (id=1), got: %s", lines[0])
	}
	if _, hasMethod := firstMsg["method"]; hasMethod {
		t.Fatalf("expected response, not notification, on first stdout line: %s", lines[0])
	}

	// 2. Before notifications/initialized: server-initiated notifications must remain gated.
	if !server.IsInitialized() {
		t.Fatalf("expected IsInitialized() to be true after successful initialize")
	}
	if server.IsClientInitialized() {
		t.Fatalf("expected IsClientInitialized() to be false before notifications/initialized")
	}
	registry.Dispatch(&lifecycle.LifecycleEvent{
		ID:        "BLI-between-handshake",
		Kind:      "backlog_item",
		EventType: lifecycle.EventTypeSchedulerCallback,
		ToStatus:  "running",
		Ts:        time.Now(),
	})
	_ = wal.Append(&lifecycle.LifecycleEvent{
		ID:        "TC-between-handshake",
		Kind:      "test_case",
		EventType: lifecycle.EventTypeReferenceLinked,
		Ts:        time.Now(),
	})
	_ = wal.Sync()
	_ = server.BroadcastMessage("should be suppressed", "task_waker", "high")
	_ = server.SendMessageToClient("should be suppressed", "info", "high")
	_ = server.SendLogInfo("should be suppressed", nil)

	// Intentional negative-assertion window: confirm pre-handshake WAL/registry events
	// remain suppressed across multiple 10ms poll ticks before notifications/initialized.
	time.Sleep(80 * time.Millisecond)
	linesAfterPreHandshake := stdout.Lines()
	if len(linesAfterPreHandshake) != 1 {
		t.Fatalf("expected still only 1 stdout line (initialize reply) before notifications/initialized, got %d:\n%s",
			len(linesAfterPreHandshake), strings.Join(linesAfterPreHandshake, "\n"))
	}

	// 3. Send notifications/initialized to complete MCP handshake.
	initedNotif := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	if err := mp.ProcessMessage(ctx, initedNotif, format, writer, ctx, opTracker); err != nil {
		t.Fatalf("ProcessMessage(notifications/initialized): %v", err)
	}
	if !server.IsClientInitialized() {
		t.Fatalf("expected IsClientInitialized() to be true after notifications/initialized")
	}

	// 4. Now a live lifecycle event MUST be delivered to stdout.
	registry.Dispatch(&lifecycle.LifecycleEvent{
		ID:        "BLI-post-handshake-live",
		Kind:      "backlog_item",
		EventType: lifecycle.EventTypeSchedulerCallback,
		ToStatus:  "completed",
		Ts:        time.Now(),
	})

	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		for _, line := range stdout.Lines()[1:] {
			if strings.Contains(line, "BLI-post-handshake-live") {
				return true
			}
		}
		return false
	})
}

// TestIssue2863_HistoricalWALEventsNotReplayedOnStart verifies that pre-existing
// historical lifecycle events in the WAL are NOT replayed when WakerEventStreamer starts.
func TestIssue2863_HistoricalWALEventsNotReplayedOnStart(t *testing.T) {
	dir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(dir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	// Pre-populate WAL with 100 historical events.
	oldTs := time.Now().Add(-6 * 24 * time.Hour)
	for i := 0; i < 100; i++ {
		if err := wal.Append(&lifecycle.LifecycleEvent{
			ID:        "BLI-old-event",
			Kind:      "backlog_item",
			EventType: lifecycle.EventTypeReferenceLinked,
			Ts:        oldTs,
		}); err != nil {
			t.Fatalf("Append historical %d: %v", i, err)
		}
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync historical: %v", err)
	}

	server := NewServer()
	defer server.shutdownCancel()
	server.SetInitialized(true)
	server.SetClientInitialized(true)

	receivedCh, sub := createTestSubscription(t, server, "hist_sub", []EventType{EventTypeTaskWaker, EventTypeLifecycleEvent})
	defer server.GetEventEmitter().Unsubscribe(sub.ID())

	registry := lifecycle.NewJobWakerRegistry()
	streamer := NewWakerEventStreamer(server,
		WithJobWakerRegistry(registry),
		WithWAL(wal),
		WithPollInterval(10*time.Millisecond),
	)
	if err := streamer.Start(context.Background()); err != nil {
		t.Fatalf("streamer.Start: %v", err)
	}
	defer streamer.Stop()

	// Confirm zero historical events streamed before appending a fresh live event.
	// Delivering BLI-fresh-live as the very first notification proves the WAL poller
	// completed a full poll tick from the tail cursor without replaying historical entries.
	streamed, _ := streamer.Stats()
	if streamed != 0 {
		t.Fatalf("expected 0 historical events streamed, got %d", streamed)
	}
	select {
	case data := <-receivedCh:
		t.Fatalf("unexpected historical event received: %s", string(data))
	default:
	}

	// Now append one fresh live event and confirm it IS delivered.
	if err := wal.Append(&lifecycle.LifecycleEvent{
		ID:        "BLI-fresh-live",
		Kind:      "backlog_item",
		EventType: lifecycle.EventTypeReferenceLinked,
		Ts:        time.Now(),
	}); err != nil {
		t.Fatalf("Append live: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync live: %v", err)
	}

	select {
	case data := <-receivedCh:
		if !strings.Contains(string(data), "BLI-fresh-live") {
			t.Fatalf("expected BLI-fresh-live notification, got: %s", string(data))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for fresh live WAL event")
	}
	if streamedAfter, _ := streamer.Stats(); streamedAfter != 1 {
		t.Fatalf("expected exactly 1 live event streamed (0 historical), got %d", streamedAfter)
	}
}

// TestIssue2863_DuplicateBurstCoalesced verifies that burst duplicate lifecycle events
// for the same (kind, id) with different WAL sequence numbers are coalesced into a single
// notification within the dedup window, while distinct objects or distinct status transitions
// still emit, and subsequent events after the window expires are delivered.
func TestIssue2863_DuplicateBurstCoalesced(t *testing.T) {
	dir := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(dir)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	server := NewServer()
	defer server.shutdownCancel()
	server.SetInitialized(true)
	server.SetClientInitialized(true)

	receivedCh, sub := createTestSubscription(t, server, "burst_sub", []EventType{EventTypeTaskWaker, EventTypeLifecycleEvent})
	defer server.GetEventEmitter().Unsubscribe(sub.ID())

	registry := lifecycle.NewJobWakerRegistry()
	dedupWindow := 150 * time.Millisecond
	streamer := NewWakerEventStreamer(server,
		WithJobWakerRegistry(registry),
		WithWAL(wal),
		WithPollInterval(15*time.Millisecond),
		WithDedupWindow(dedupWindow),
	)
	if err := streamer.Start(context.Background()); err != nil {
		t.Fatalf("streamer.Start: %v", err)
	}
	defer streamer.Stop()

	// Append 57 duplicate WAL events for the same (backlog_item, BLI-burst-57) with distinct Seq.
	for i := 0; i < 57; i++ {
		if err := wal.Append(&lifecycle.LifecycleEvent{
			ID:        "BLI-burst-57",
			Kind:      "backlog_item",
			EventType: lifecycle.EventTypeReferenceLinked,
			Ts:        time.Now(),
		}); err != nil {
			t.Fatalf("Append burst %d: %v", i, err)
		}
	}
	// Also append 1 distinct object and 1 distinct status transition on BLI-burst-57.
	if err := wal.Append(&lifecycle.LifecycleEvent{
		ID:        "TC-distinct-1",
		Kind:      "test_case",
		EventType: lifecycle.EventTypeReferenceLinked,
		Ts:        time.Now(),
	}); err != nil {
		t.Fatalf("Append distinct: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		ID:         "BLI-burst-57",
		Kind:       "backlog_item",
		EventType:  lifecycle.EventTypeStatusTransition,
		FromStatus: "in_progress",
		ToStatus:   "completed",
		Ts:         time.Now(),
	}); err != nil {
		t.Fatalf("Append status transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync burst: %v", err)
	}

	// Collect all delivered notifications over a brief window.
	var received []string
	deadline := time.Now().Add(2 * time.Second)
	for len(received) < 3 && time.Now().Before(deadline) {
		select {
		case data := <-receivedCh:
			received = append(received, string(data))
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Wait until the entire burst batch (3 streamed + >=56 coalesced duplicates) is processed.
	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		streamed, dropped := streamer.Stats()
		return streamed >= 3 && dropped >= 56
	})
drain:
	for {
		select {
		case data := <-receivedCh:
			received = append(received, string(data))
		default:
			break drain
		}
	}

	if len(received) != 3 {
		t.Fatalf("expected exactly 3 coalesced notifications (1x BLI-burst-57 field update, 1x TC-distinct-1, 1x BLI-burst-57 status transition), got %d:\n%s",
			len(received), strings.Join(received, "\n"))
	}

	streamed, dropped := streamer.Stats()
	if streamed != 3 {
		t.Errorf("expected streamed=3, got %d", streamed)
	}
	if dropped < 56 {
		t.Errorf("expected at least 56 coalesced/dropped duplicates, got %d", dropped)
	}

	// Expire dedupWindow deterministically by backdating recentEvents timestamps.
	streamer.recentMu.Lock()
	expired := time.Now().Add(-dedupWindow - 30*time.Millisecond)
	for k := range streamer.recentEvents {
		streamer.recentEvents[k] = expired
	}
	streamer.recentMu.Unlock()
	if err := wal.Append(&lifecycle.LifecycleEvent{
		ID:        "BLI-burst-57",
		Kind:      "backlog_item",
		EventType: lifecycle.EventTypeReferenceLinked,
		Ts:        time.Now(),
	}); err != nil {
		t.Fatalf("Append post-window event: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync post-window event: %v", err)
	}

	select {
	case data := <-receivedCh:
		if !strings.Contains(string(data), "BLI-burst-57") {
			t.Fatalf("expected post-window BLI-burst-57 event, got: %s", string(data))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for post-dedup-window event")
	}
}
