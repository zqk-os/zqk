package bridge

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

type countingEgressAdapter struct {
	ch    Channel
	calls atomic.Int64
	err   error
}

func (a *countingEgressAdapter) Channel() Channel { return a.ch }

func (a *countingEgressAdapter) Send(_ context.Context, _ EgressMessage) error {
	a.calls.Add(1)
	return a.err
}

func TestEgressRouter_ReceiptsAndMetrics_IdempotentDedupAcrossRestarts(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	receiptsPath := filepath.Join(tmpDir, DefaultReceiptsFileName)

	tick := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		cur := tick
		tick = tick.Add(15 * time.Millisecond)
		return cur
	}

	sharedMetrics := NewBridgeMetricsWithConfig(DefaultMaxMetricChannels, nowFn)
	store1, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:    receiptsPath,
		BaseDir: tmpDir,
		Metrics: sharedMetrics,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore(1): %v", err)
	}

	slackAdapter := &countingEgressAdapter{ch: ChannelSlack}
	teamsAdapter := &countingEgressAdapter{ch: ChannelTeams}
	reg := NewEgressRegistry()
	if err := reg.Register(slackAdapter); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	if err := reg.Register(teamsAdapter); err != nil {
		t.Fatalf("register teams: %v", err)
	}

	router1 := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		Receipts:       store1,
		Metrics:        sharedMetrics,
		DisableRetries: true,
		Now:            nowFn,
	})
	if router1.Receipts() != store1 {
		t.Fatalf("Receipts() accessor mismatch")
	}
	if router1.BridgeMetrics() != sharedMetrics {
		t.Fatalf("BridgeMetrics() accessor mismatch")
	}

	msg := EgressMessage{
		EventID:   "EVT-100",
		InReplyTo: "ext:slack:corr-1",
		Channel:   ChannelSlack,
		Recipient: "C12345",
		Body:      "hello world",
	}

	// First dispatch delivers and persists receipt.
	if err := router1.Dispatch(context.Background(), msg); err != nil {
		t.Fatalf("first dispatch: %v", err)
	}
	if got := slackAdapter.calls.Load(); got != 1 {
		t.Fatalf("expected 1 adapter call, got %d", got)
	}
	rec, ok := store1.Lookup(ChannelSlack, "ext:slack:corr-1")
	if !ok || rec.Status != DeliveryStatusSent || rec.AttemptCount != 1 {
		t.Fatalf("unexpected persisted receipt: ok=%v rec=%+v", ok, rec)
	}

	// Second dispatch with same (Channel, InReplyTo) is suppressed idempotently.
	if err := router1.Dispatch(context.Background(), msg); err != nil {
		t.Fatalf("duplicate dispatch: %v", err)
	}
	if got := slackAdapter.calls.Load(); got != 1 {
		t.Fatalf("duplicate dispatch must not re-invoke adapter: got %d calls", got)
	}

	snap1 := sharedMetrics.Snapshot()
	if snap1.Totals.Sent != 1 || snap1.Totals.Deduplicated != 1 {
		t.Fatalf("expected sent=1 deduplicated=1 without double-counting, got %+v", snap1.Totals)
	}

	// Same InReplyTo on a different channel is delivered independently.
	teamsMsg := msg
	teamsMsg.Channel = ChannelTeams
	if err := router1.Dispatch(context.Background(), teamsMsg); err != nil {
		t.Fatalf("teams dispatch: %v", err)
	}
	if got := teamsAdapter.calls.Load(); got != 1 {
		t.Fatalf("expected 1 teams adapter call, got %d", got)
	}

	// Simulate process restart: load a brand-new store & router from the same JSONL file.
	metrics2 := NewBridgeMetricsWithConfig(DefaultMaxMetricChannels, nowFn)
	store2, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:    receiptsPath,
		BaseDir: tmpDir,
		Metrics: metrics2,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore(2): %v", err)
	}
	router2 := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		Receipts:       store2,
		DisableRetries: true,
		Now:            nowFn,
	})
	if router2.BridgeMetrics() != metrics2 {
		t.Fatalf("expected router2.BridgeMetrics() to default to store2.Metrics()")
	}

	if err := router2.Dispatch(context.Background(), msg); err != nil {
		t.Fatalf("post-restart duplicate dispatch: %v", err)
	}
	if got := slackAdapter.calls.Load(); got != 1 {
		t.Fatalf("post-restart duplicate dispatch must suppress external send: got %d calls", got)
	}
	snap2 := router2.BridgeMetrics().Snapshot()
	if snap2.Totals.Deduplicated != 1 || snap2.Totals.Sent != 0 {
		t.Fatalf("expected post-restart deduplicated=1 sent=0, got %+v", snap2.Totals)
	}
}

func TestEgressRouter_ReceiptsAndMetrics_FailureDLQAndRedaction(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	secretBearer := "Bearer tok_super_secret_bridge_999"
	secretBot := "/bot987654321:AAFakeSecretTokenXYZ/sendMessage"

	failAdapter := &countingEgressAdapter{
		ch:  ChannelTelegram,
		err: errfmt.Errorf("upstream 502 with %s and %s", secretBearer, secretBot),
	}
	reg := NewEgressRegistry()
	if err := reg.Register(failAdapter); err != nil {
		t.Fatalf("register telegram: %v", err)
	}

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:    filepath.Join(tmpDir, DefaultReceiptsFileName),
		BaseDir: tmpDir,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore: %v", err)
	}

	// With DLQPath configured -> DeliveryStatusDLQ.
	dlqRouter := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		Receipts:       store,
		DLQPath:        filepath.Join(tmpDir, DefaultDLQFileName),
		DisableRetries: true,
	})
	err = dlqRouter.Dispatch(context.Background(), EgressMessage{
		EventID:   "EVT-DLQ-1",
		InReplyTo: "ext:telegram:dlq-1",
		Channel:   ChannelTelegram,
		Target:    "chat-42",
		Body:      "alert",
	})
	if err == nil {
		t.Fatal("expected dispatch error on failing adapter")
	}

	rec, ok := store.Lookup(ChannelTelegram, "ext:telegram:dlq-1")
	if !ok || rec.Status != DeliveryStatusDLQ {
		t.Fatalf("expected DLQ receipt, got ok=%v rec=%+v", ok, rec)
	}
	for _, secret := range []string{"tok_super_secret_bridge_999", "987654321:AAFakeSecretTokenXYZ"} {
		if strings.Contains(rec.ErrorSummary, secret) {
			t.Fatalf("secret %q leaked in receipt ErrorSummary: %q", secret, rec.ErrorSummary)
		}
	}

	snap := dlqRouter.BridgeMetrics().Snapshot()
	if snap.Totals.DLQ != 1 || !snap.CredentialsRedacted {
		t.Fatalf("unexpected DLQ metrics snapshot: %+v", snap)
	}
	for _, ch := range snap.Channels {
		for _, secret := range []string{"tok_super_secret_bridge_999", "987654321:AAFakeSecretTokenXYZ"} {
			if strings.Contains(ch.LastErrorSummary, secret) {
				t.Fatalf("secret %q leaked in metrics LastErrorSummary: %q", secret, ch.LastErrorSummary)
			}
		}
	}

	// Without DLQPath configured -> DeliveryStatusFailed.
	noDLQRouter := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		Receipts:       store,
		DisableRetries: true,
	})
	err = noDLQRouter.Dispatch(context.Background(), EgressMessage{
		EventID:   "EVT-FAIL-1",
		InReplyTo: "ext:telegram:fail-1",
		Channel:   ChannelTelegram,
		Body:      "alert",
	})
	if err == nil {
		t.Fatal("expected dispatch error")
	}
	recFail, ok := store.Lookup(ChannelTelegram, "ext:telegram:fail-1")
	if !ok || recFail.Status != DeliveryStatusFailed {
		t.Fatalf("expected failed receipt, got ok=%v rec=%+v", ok, recFail)
	}
}

func TestEgressRouter_ReceiptsAndMetrics_NilSafeAndEdgeCases(t *testing.T) {
	t.Parallel()

	var nilRouter *EgressRouter
	if nilRouter.Receipts() != nil || nilRouter.BridgeMetrics() != nil {
		t.Fatal("nil EgressRouter accessors must return nil")
	}
	if m := nilRouter.Metrics(); m.Sent != 0 || m.DeadLettered != 0 {
		t.Fatalf("nil EgressRouter.Metrics() must return zero struct, got %+v", m)
	}

	// Separate BridgeMetrics instance from DeliveryReceiptStore.Metrics().
	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore: %v", err)
	}
	separateMetrics := NewBridgeMetrics()
	adapter := &countingEgressAdapter{ch: ChannelGeneric}
	reg := NewEgressRegistry()
	if err := reg.Register(adapter); err != nil {
		t.Fatalf("register generic: %v", err)
	}

	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		Receipts:       store,
		Metrics:        separateMetrics,
		DisableRetries: true,
	})

	// 1. Dispatch without InReplyTo still records metrics without touching receipt store.
	if err := router.Dispatch(context.Background(), EgressMessage{
		Channel: ChannelGeneric,
		Body:    "no correlation key",
	}); err != nil {
		t.Fatalf("dispatch without InReplyTo: %v", err)
	}
	if store.Count() != 0 {
		t.Fatalf("expected 0 receipts when InReplyTo is empty, got %d", store.Count())
	}
	if separateMetrics.Snapshot().Totals.Sent != 1 {
		t.Fatalf("expected separateMetrics sent=1, got %+v", separateMetrics.Snapshot().Totals)
	}

	// 2. Dispatch with InReplyTo records to both store and separateMetrics; dedup updates both.
	corrMsg := EgressMessage{
		InReplyTo: "ext:generic:sep-1",
		Channel:   ChannelGeneric,
		Body:      "correlated",
	}
	if err := router.Dispatch(context.Background(), corrMsg); err != nil {
		t.Fatalf("first correlated dispatch: %v", err)
	}
	if err := router.Dispatch(context.Background(), corrMsg); err != nil {
		t.Fatalf("second correlated dispatch: %v", err)
	}
	if separateMetrics.Snapshot().Totals.Sent != 2 || separateMetrics.Snapshot().Totals.Deduplicated != 1 {
		t.Fatalf("unexpected separateMetrics totals: %+v", separateMetrics.Snapshot().Totals)
	}
	if store.Metrics().Snapshot().Totals.Sent != 1 || store.Metrics().Snapshot().Totals.Deduplicated != 1 {
		t.Fatalf("unexpected store metrics totals: %+v", store.Metrics().Snapshot().Totals)
	}

	// 3. Missing channel, unknown channel, and cancelled context record failures safely.
	if err := router.Dispatch(context.Background(), EgressMessage{Body: "no channel"}); err == nil {
		t.Fatal("expected error for missing channel")
	}
	if err := router.Dispatch(context.Background(), EgressMessage{Channel: Channel("unknown"), Body: "bad ch"}); err == nil {
		t.Fatal("expected error for unknown channel")
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := router.Dispatch(canceledCtx, EgressMessage{Channel: ChannelGeneric, InReplyTo: "ext:generic:cancel-1", Body: "cancel"}); err == nil {
		t.Fatal("expected error for canceled context")
	}
	if separateMetrics.Snapshot().Totals.Failed < 3 {
		t.Fatalf("expected at least 3 failed outcomes, got %+v", separateMetrics.Snapshot().Totals)
	}
}
