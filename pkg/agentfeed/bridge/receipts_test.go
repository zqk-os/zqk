package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDeliveryReceiptStore_RecordLookupRecentAndIdempotency(t *testing.T) {
	t.Parallel()

	baseTime := time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC)
	tick := 0
	clock := func() time.Time {
		tick++
		return baseTime.Add(time.Duration(tick) * time.Second)
	}

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Capacity: 16,
		Now:      clock,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore err = %v", err)
	}
	if store.Capacity() != 16 || store.Count() != 0 || store.Path() != "" {
		t.Fatalf("unexpected initial store state: cap=%d count=%d path=%q", store.Capacity(), store.Count(), store.Path())
	}

	// Record initial receipt.
	recorded, err := store.Record(DeliveryReceipt{
		InReplyTo:         "ext:slack:evt-100",
		Channel:           " SLACK ",
		Recipient:         "U-OPS-1",
		ExternalMessageID: "ts-100",
		Status:            DeliveryStatusSent,
		AttemptCount:      1,
		LatencyMs:         42,
	})
	if err != nil || !recorded {
		t.Fatalf("Record first = (%v, %v), want (true, nil)", recorded, err)
	}

	// Duplicate (Channel, InReplyTo) is idempotently deduplicated without double-counting metrics.
	recorded, err = store.Record(DeliveryReceipt{
		InReplyTo:         "ext:slack:evt-100",
		Channel:           ChannelSlack,
		Recipient:         "U-OPS-1",
		ExternalMessageID: "ts-100-dup",
		Status:            DeliveryStatusSent,
		AttemptCount:      2,
		LatencyMs:         999,
	})
	if err != nil || recorded {
		t.Fatalf("Record duplicate = (%v, %v), want (false, nil)", recorded, err)
	}

	// Same InReplyTo on a different channel is correlated independently.
	recorded, err = store.Record(DeliveryReceipt{
		InReplyTo:         "ext:slack:evt-100",
		Channel:           ChannelTeams,
		Recipient:         "teams-user-1",
		ExternalMessageID: "teams-msg-1",
		Status:            DeliveryStatusDLQ,
		AttemptCount:      3,
		LatencyMs:         120,
		ErrorSummary:      "upstream 503",
	})
	if err != nil || !recorded {
		t.Fatalf("Record second channel = (%v, %v), want (true, nil)", recorded, err)
	}

	// Empty channel defaults to ChannelGeneric.
	recorded, err = store.Record(DeliveryReceipt{
		InReplyTo:    "ext:generic:evt-200",
		Status:       DeliveryStatusSuppressed,
		AttemptCount: -5,
		LatencyMs:    -10,
	})
	if err != nil || !recorded {
		t.Fatalf("Record generic = (%v, %v), want (true, nil)", recorded, err)
	}

	// Verify Lookup returns defensive copies and original receipt was preserved on duplicate.
	got, ok := store.Lookup(ChannelSlack, "ext:slack:evt-100")
	if !ok {
		t.Fatal("expected Lookup hit for slack receipt")
	}
	if got.ExternalMessageID != "ts-100" || got.LatencyMs != 42 || got.Channel != ChannelSlack {
		t.Fatalf("unexpected slack receipt: %+v", got)
	}
	got.ExternalMessageID = "mutated-copy"
	gotAgain, _ := store.Lookup(ChannelSlack, "ext:slack:evt-100")
	if gotAgain.ExternalMessageID != "ts-100" {
		t.Fatalf("Lookup did not return defensive copy: %+v", gotAgain)
	}

	// Negative attempt/latency values clamped to 0.
	genRec, ok := store.Lookup("", "ext:generic:evt-200")
	if !ok || genRec.Channel != ChannelGeneric || genRec.AttemptCount != 0 || genRec.LatencyMs != 0 {
		t.Fatalf("unexpected generic receipt: ok=%v rec=%+v", ok, genRec)
	}

	// Lookup misses.
	if _, ok := store.Lookup(ChannelSlack, ""); ok {
		t.Fatal("expected miss for empty inReplyTo")
	}
	if _, ok := store.Lookup(ChannelDiscord, "ext:slack:evt-100"); ok {
		t.Fatal("expected miss for unrecorded channel")
	}

	// Recent returns chronological order and respects limit.
	all := store.Recent(0)
	if len(all) != 3 {
		t.Fatalf("Recent(0) len = %d, want 3", len(all))
	}
	if all[0].Channel != ChannelSlack || all[1].Channel != ChannelTeams || all[2].Channel != ChannelGeneric {
		t.Fatalf("unexpected Recent(0) order: %+v", all)
	}
	lastTwo := store.Recent(2)
	if len(lastTwo) != 2 || lastTwo[0].Channel != ChannelTeams || lastTwo[1].Channel != ChannelGeneric {
		t.Fatalf("unexpected Recent(2): %+v", lastTwo)
	}

	// Verify BridgeMetrics did not double-count deduplicated delivery.
	snap := store.Metrics().Snapshot()
	if !snap.CredentialsRedacted {
		t.Fatal("expected CredentialsRedacted=true in metrics snapshot")
	}
	if snap.Totals.Sent != 1 || snap.Totals.DLQ != 1 || snap.Totals.Suppressed != 1 || snap.Totals.Deduplicated != 1 {
		t.Fatalf("unexpected totals: %+v", snap.Totals)
	}
	slackMetrics, ok := store.Metrics().ChannelSnapshot(ChannelSlack)
	if !ok || slackMetrics.Sent != 1 || slackMetrics.Deduplicated != 1 || slackMetrics.TotalLatencyMs != 42 {
		t.Fatalf("unexpected slack metrics: ok=%v m=%+v", ok, slackMetrics)
	}
}

func TestDeliveryReceiptStore_PersistenceAtomicAndCorruptLineSkip(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	receiptsPath := filepath.Join(tmp, "state", "delivery_receipts.jsonl")
	now := time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC)

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:     receiptsPath,
		BaseDir:  tmp,
		Capacity: 10,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore err = %v", err)
	}

	for i := 0; i < 3; i++ {
		recorded, recErr := store.Record(DeliveryReceipt{
			InReplyTo:         fmt.Sprintf("ext:slack:persist-%d", i),
			Channel:           ChannelSlack,
			Recipient:         "U-1",
			ExternalMessageID: fmt.Sprintf("msg-%d", i),
			Status:            DeliveryStatusSent,
			AttemptCount:      1,
			LatencyMs:         int64(10 + i),
		})
		if recErr != nil || !recorded {
			t.Fatalf("Record %d = (%v, %v)", i, recorded, recErr)
		}
	}

	// Append corrupt JSONL lines, blank lines, missing correlation key, invalid status, and duplicate line.
	existing, err := fileutil.ReadFile(receiptsPath)
	if err != nil {
		t.Fatalf("ReadFile err = %v", err)
	}
	var mixed bytes.Buffer
	mixed.Write(existing)
	mixed.WriteString("\n")
	mixed.WriteString("{corrupt json line\n")
	mixed.WriteString(`{"in_reply_to":"","channel":"slack","status":"sent"}` + "\n")
	mixed.WriteString(`{"in_reply_to":"ext:slack:bad-status","channel":"slack","status":"bogus"}` + "\n")
	mixed.WriteString(`{"in_reply_to":"ext:slack:persist-0","channel":"slack","status":"sent","latency_ms":999}` + "\n")
	mixed.WriteString(`{"in_reply_to":"ext:teams:valid-after-corrupt","channel":"teams","status":"failed","attempt_count":-1,"latency_ms":-3,"error_summary":"timeout"}` + "\n")
	if err := fileutil.WriteDurableSecureFile(receiptsPath, mixed.Bytes()); err != nil {
		t.Fatalf("WriteDurableSecureFile err = %v", err)
	}

	// Reloading must skip corrupt lines safely without crashing and retain valid records.
	reloaded, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:     receiptsPath,
		BaseDir:  tmp,
		Capacity: 10,
	})
	if err != nil {
		t.Fatalf("reload NewDeliveryReceiptStore err = %v", err)
	}
	if reloaded.CorruptLines() != 3 {
		t.Fatalf("CorruptLines = %d, want 3", reloaded.CorruptLines())
	}
	if reloaded.Count() != 4 {
		t.Fatalf("reloaded Count = %d, want 4", reloaded.Count())
	}
	rec, ok := reloaded.Lookup(ChannelTeams, "ext:teams:valid-after-corrupt")
	if !ok || rec.Status != DeliveryStatusFailed || rec.AttemptCount != 0 || rec.LatencyMs != 0 {
		t.Fatalf("unexpected reloaded teams receipt: ok=%v rec=%+v", ok, rec)
	}
	// Duplicate on disk did not overwrite original latency.
	orig, ok := reloaded.Lookup(ChannelSlack, "ext:slack:persist-0")
	if !ok || orig.LatencyMs != 10 {
		t.Fatalf("unexpected reloaded slack-0 receipt: ok=%v rec=%+v", ok, orig)
	}
}

func TestDeliveryReceiptStore_NegativeBoundariesAndPathTraversal(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()

	// Path traversal and NUL byte rejection.
	badPaths := []struct {
		name    string
		baseDir string
		path    string
	}{
		{name: "relative_parent", path: "../escape/receipts.jsonl"},
		{name: "embedded_parent", path: filepath.Join(tmp, "a") + "/../escape.jsonl"},
		{name: "windows_parent", path: `sub\..\escape.jsonl`},
		{name: "nul_byte_path", path: "receipts\x00.jsonl"},
		{name: "nul_byte_basedir", baseDir: tmp + "\x00", path: "receipts.jsonl"},
		{name: "parent_basedir", baseDir: "../outside", path: "receipts.jsonl"},
		{name: "abs_escapes_basedir", baseDir: filepath.Join(tmp, "confined"), path: filepath.Join(tmp, "outside.jsonl")},
	}
	for _, tc := range badPaths {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
				BaseDir: tc.baseDir,
				Path:    tc.path,
			})
			if !errors.Is(err, ErrInvalidReceiptPath) {
				t.Fatalf("expected ErrInvalidReceiptPath for %+v, got %v", tc, err)
			}
		})
	}

	// Valid relative path confined under BaseDir succeeds.
	confined, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		BaseDir: tmp,
		Path:    filepath.Join("nested", "receipts.jsonl"),
	})
	if err != nil {
		t.Fatalf("expected valid confined relative path, got %v", err)
	}
	if !strings.HasPrefix(confined.Path(), filepath.Clean(tmp)) {
		t.Fatalf("confined path %q not under %q", confined.Path(), tmp)
	}

	// Fail closed on empty correlation key and invalid status.
	if _, err := confined.Record(DeliveryReceipt{
		InReplyTo: "   ",
		Channel:   ChannelSlack,
		Status:    DeliveryStatusSent,
	}); !errors.Is(err, ErrEmptyCorrelationKey) {
		t.Fatalf("expected ErrEmptyCorrelationKey, got %v", err)
	}
	if _, err := confined.Record(DeliveryReceipt{
		InReplyTo: "ext:slack:bad-status",
		Channel:   ChannelSlack,
		Status:    DeliveryStatus("unknown"),
	}); !errors.Is(err, ErrInvalidDeliveryStatus) {
		t.Fatalf("expected ErrInvalidDeliveryStatus, got %v", err)
	}

	// Nil store safety.
	var nilStore *DeliveryReceiptStore
	if _, err := nilStore.Record(DeliveryReceipt{InReplyTo: "x", Status: DeliveryStatusSent}); !errors.Is(err, ErrNilReceiptStore) {
		t.Fatalf("expected ErrNilReceiptStore, got %v", err)
	}
	if _, ok := nilStore.Lookup(ChannelSlack, "x"); ok {
		t.Fatal("expected nil store Lookup=false")
	}
	if len(nilStore.Recent(5)) != 0 || nilStore.Count() != 0 || nilStore.Capacity() != 0 ||
		nilStore.CorruptLines() != 0 || nilStore.EvictedCount() != 0 || nilStore.Path() != "" || nilStore.Metrics() != nil {
		t.Fatal("expected zero values on nil store accessors")
	}

	// Oversized file fails closed on load.
	oversizedPath := filepath.Join(tmp, "oversized.jsonl")
	oversizedData := bytes.Repeat([]byte("a"), maxReceiptFileBytes+1)
	if err := fileutil.WriteDurableSecureFile(oversizedPath, oversizedData); err != nil {
		t.Fatalf("write oversized file: %v", err)
	}
	if _, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{Path: oversizedPath}); !errors.Is(err, ErrReceiptFileTooLarge) {
		t.Fatalf("expected ErrReceiptFileTooLarge, got %v", err)
	}
}

func TestDeliveryReceiptStore_BoundedRingEvictionHighCardinality(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	receiptsPath := filepath.Join(tmp, "bounded_receipts.jsonl")
	const (
		capSize = 8
		total   = 64
	)

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:     receiptsPath,
		Capacity: capSize,
	})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore err = %v", err)
	}

	for i := 0; i < total; i++ {
		recorded, recErr := store.Record(DeliveryReceipt{
			InReplyTo: fmt.Sprintf("ext:slack:ring-%03d", i),
			Channel:   ChannelSlack,
			Status:    DeliveryStatusSent,
			LatencyMs: int64(i),
		})
		if recErr != nil || !recorded {
			t.Fatalf("Record %d = (%v, %v)", i, recorded, recErr)
		}
	}

	if store.Count() != capSize {
		t.Fatalf("Count = %d, want %d", store.Count(), capSize)
	}
	if store.EvictedCount() != total-capSize {
		t.Fatalf("EvictedCount = %d, want %d", store.EvictedCount(), total-capSize)
	}

	// Oldest entries must be evicted; newest capSize entries must be retained.
	if _, ok := store.Lookup(ChannelSlack, "ext:slack:ring-000"); ok {
		t.Fatal("expected oldest receipt ring-000 to be evicted")
	}
	if _, ok := store.Lookup(ChannelSlack, fmt.Sprintf("ext:slack:ring-%03d", total-1)); !ok {
		t.Fatal("expected newest receipt to be retained")
	}

	// Reload with smaller capacity also enforces eviction on load.
	smaller, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Path:     receiptsPath,
		Capacity: 4,
	})
	if err != nil {
		t.Fatalf("reload smaller capacity err = %v", err)
	}
	if smaller.Count() != 4 || smaller.EvictedCount() != 4 {
		t.Fatalf("smaller reload: count=%d evicted=%d, want 4/4", smaller.Count(), smaller.EvictedCount())
	}

	// Capacity above MaxReceiptStoreCapacity is clamped.
	clamped, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{
		Capacity: MaxReceiptStoreCapacity + 500,
	})
	if err != nil {
		t.Fatalf("clamped store err = %v", err)
	}
	if clamped.Capacity() != MaxReceiptStoreCapacity {
		t.Fatalf("clamped Capacity = %d, want %d", clamped.Capacity(), MaxReceiptStoreCapacity)
	}
}

func TestDeliveryReceiptStore_RedactsCredentialsFromReceiptsAndMetrics(t *testing.T) {
	t.Parallel()

	secretBearer := "synthetic-bearer-998877"
	secretQuery := "synthetic-query-secret-5544"
	secretWebhookSeg := "SYNTH/WEBHOOK/SECRET99"
	secretPass := "synthetic-pass-3322"
	secretInline := "synthetic-inline-key-1100"

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{Capacity: 16})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore err = %v", err)
	}

	rawErr := "POST https://user:" + secretPass + "@hooks.example.com/webhooks/" + secretWebhookSeg +
		"?token=" + secretQuery + " failed: Authorization: Bearer " + secretBearer + " api_key=" + secretInline

	recorded, err := store.Record(DeliveryReceipt{
		InReplyTo:         "ext:slack:secret-check",
		Channel:           Channel("https://hooks.example.com/webhooks/" + secretWebhookSeg),
		Recipient:         "token=" + secretInline,
		ExternalMessageID: "Bearer " + secretBearer,
		Status:            DeliveryStatusFailed,
		AttemptCount:      2,
		LatencyMs:         55,
		ErrorSummary:      rawErr,
	})
	if err != nil || !recorded {
		t.Fatalf("Record err = (%v, %v)", recorded, err)
	}

	// Verify receipt redaction.
	recent := store.Recent(1)
	if len(recent) != 1 {
		t.Fatalf("expected 1 receipt, got %d", len(recent))
	}
	r := recent[0]
	leaks := []string{secretBearer, secretQuery, secretWebhookSeg, secretPass, secretInline}
	fields := []string{string(r.Channel), r.Recipient, r.ExternalMessageID, r.ErrorSummary}
	for _, field := range fields {
		for _, secret := range leaks {
			if strings.Contains(field, secret) {
				t.Fatalf("secret %q leaked in receipt field %q", secret, field)
			}
		}
	}

	// Verify metrics snapshot redaction.
	snap := store.Metrics().Snapshot()
	if !snap.CredentialsRedacted {
		t.Fatal("expected CredentialsRedacted=true")
	}
	if len(snap.Channels) != 1 {
		t.Fatalf("expected 1 channel metric, got %d", len(snap.Channels))
	}
	cm := snap.Channels[0]
	for _, field := range []string{string(cm.Channel), cm.LastErrorSummary} {
		for _, secret := range leaks {
			if strings.Contains(field, secret) {
				t.Fatalf("secret %q leaked in metrics field %q", secret, field)
			}
		}
	}

	// Verify overly long error summary is bounded.
	longSummary := strings.Repeat("x", maxErrorSummaryLen+200)
	if _, err := store.Record(DeliveryReceipt{
		InReplyTo:    "ext:slack:long-err",
		Channel:      ChannelSlack,
		Status:       DeliveryStatusFailed,
		ErrorSummary: longSummary,
	}); err != nil {
		t.Fatalf("Record long error err = %v", err)
	}
	longRec, ok := store.Lookup(ChannelSlack, "ext:slack:long-err")
	if !ok || len(longRec.ErrorSummary) != maxErrorSummaryLen {
		t.Fatalf("expected ErrorSummary capped at %d, got len=%d", maxErrorSummaryLen, len(longRec.ErrorSummary))
	}
}

func TestDeliveryReceiptStore_PersistFailureRollsBackMemory(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	// Use an existing directory path as target file to force atomic write failure on Record.
	dirAsFile := filepath.Join(tmp, "existing_dir")
	if err := fileutil.EnsureDir(dirAsFile); err != nil {
		t.Fatalf("EnsureDir err = %v", err)
	}

	// Construct store pointing to a valid file first, fill to capacity 1, then point to failing path via new store.
	store := &DeliveryReceiptStore{
		path:     dirAsFile,
		capacity: 1,
		byKey:    make(map[receiptKey]DeliveryReceipt, 1),
		order:    make([]receiptKey, 0, 1),
		metrics:  NewBridgeMetrics(),
		now:      func() time.Time { return time.Now().UTC() },
	}

	// First record fails to persist; memory must remain empty.
	if _, err := store.Record(DeliveryReceipt{
		InReplyTo: "ext:slack:fail-1",
		Channel:   ChannelSlack,
		Status:    DeliveryStatusSent,
	}); err == nil {
		t.Fatal("expected persistence error when target path is a directory")
	}
	if store.Count() != 0 {
		t.Fatalf("expected rollback to Count=0, got %d", store.Count())
	}

	// Seed 1 entry in memory, then trigger eviction + persist failure; evicted entry must be restored.
	seedKey := receiptKey{channel: ChannelSlack, inReplyTo: "ext:slack:seed"}
	store.byKey[seedKey] = DeliveryReceipt{InReplyTo: "ext:slack:seed", Channel: ChannelSlack, Status: DeliveryStatusSent}
	store.order = []receiptKey{seedKey}

	if _, err := store.Record(DeliveryReceipt{
		InReplyTo: "ext:slack:fail-2",
		Channel:   ChannelSlack,
		Status:    DeliveryStatusSent,
	}); err == nil {
		t.Fatal("expected persistence error on eviction write")
	}
	if store.Count() != 1 || store.EvictedCount() != 0 {
		t.Fatalf("expected rollback to count=1 evicted=0, got count=%d evicted=%d", store.Count(), store.EvictedCount())
	}
	if _, ok := store.Lookup(ChannelSlack, "ext:slack:seed"); !ok {
		t.Fatal("expected evicted seed entry to be restored on persist failure")
	}
}

func TestBridgeMetrics_CountersSortingBoundedChannelsAndReset(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	m := NewBridgeMetricsWithConfig(2, func() time.Time { return now })

	m.RecordOutcome(ChannelTeams, DeliveryStatusSent, 100*time.Millisecond)
	m.RecordOutcome(ChannelSlack, DeliveryStatusSent, 20*time.Millisecond)
	m.RecordOutcome(ChannelSlack, DeliveryStatusFailed, 40*time.Millisecond)
	m.RecordOutcome(ChannelSlack, DeliveryStatusDLQ, 60*time.Millisecond)
	m.RecordOutcome(ChannelSlack, DeliveryStatusSuppressed, -5*time.Millisecond)
	m.RecordOutcome(ChannelSlack, DeliveryStatus("invalid"), 50*time.Millisecond) // ignored
	m.RecordDeduplicated(ChannelSlack)

	// Exceeding maxChannels=2 routes additional distinct channels into ChannelOverflow.
	m.RecordOutcome(ChannelDiscord, DeliveryStatusSent, 15*time.Millisecond)
	m.RecordOutcome(ChannelSMS, DeliveryStatusFailed, 25*time.Millisecond)

	snap := m.Snapshot()
	if len(snap.Channels) != 3 {
		t.Fatalf("expected 3 buckets (2 + overflow), got %d: %+v", len(snap.Channels), snap.Channels)
	}
	// Deterministic sorted order: other, slack, teams.
	if snap.Channels[0].Channel != ChannelOverflow || snap.Channels[1].Channel != ChannelSlack || snap.Channels[2].Channel != ChannelTeams {
		t.Fatalf("expected sorted channels [other slack teams], got [%s %s %s]",
			snap.Channels[0].Channel, snap.Channels[1].Channel, snap.Channels[2].Channel)
	}

	slack, ok := m.ChannelSnapshot(ChannelSlack)
	if !ok {
		t.Fatal("expected slack channel snapshot")
	}
	if slack.Sent != 1 || slack.Failed != 1 || slack.DLQ != 1 || slack.Suppressed != 1 || slack.Deduplicated != 1 {
		t.Fatalf("unexpected slack counts: %+v", slack)
	}
	if slack.TotalLatencyMs != 120 || slack.MaxLatencyMs != 60 || slack.AvgLatencyMs != 30 {
		t.Fatalf("unexpected slack latencies: %+v", slack)
	}
	if _, ok := m.ChannelSnapshot(ChannelGeneric); ok {
		t.Fatal("expected miss for unrecorded channel")
	}

	if snap.Totals.Sent != 3 || snap.Totals.Failed != 2 || snap.Totals.DLQ != 1 || snap.Totals.Suppressed != 1 || snap.Totals.Deduplicated != 1 {
		t.Fatalf("unexpected totals: %+v", snap.Totals)
	}
	if snap.Totals.MaxLatencyMs != 100 {
		t.Fatalf("Totals.MaxLatencyMs = %d, want 100", snap.Totals.MaxLatencyMs)
	}

	m.Reset()
	afterReset := m.Snapshot()
	if len(afterReset.Channels) != 0 || afterReset.Totals.Sent != 0 {
		t.Fatalf("expected empty snapshot after Reset, got %+v", afterReset)
	}

	// Nil receiver safety.
	var nilMetrics *BridgeMetrics
	nilMetrics.RecordOutcome(ChannelSlack, DeliveryStatusSent, time.Millisecond)
	nilMetrics.RecordDeduplicated(ChannelSlack)
	nilMetrics.Reset()
	if snap := nilMetrics.Snapshot(); !snap.CredentialsRedacted || len(snap.Channels) != 0 {
		t.Fatalf("unexpected nil metrics snapshot: %+v", snap)
	}
	if _, ok := nilMetrics.ChannelSnapshot(ChannelSlack); ok {
		t.Fatal("expected nil metrics ChannelSnapshot=false")
	}
}

func TestResolveReceiptsPath(t *testing.T) {
	t.Parallel()

	if got := DefaultReceiptsPath(""); got != DefaultReceiptsRelPath {
		t.Fatalf("DefaultReceiptsPath empty = %q, want %q", got, DefaultReceiptsRelPath)
	}
	root := t.TempDir()
	got, err := ResolveReceiptsPath(root, "")
	if err != nil {
		t.Fatalf("ResolveReceiptsPath default err = %v", err)
	}
	want := filepath.Join(paths.StateDirPath(root), DefaultDLQFeedSubdir, DefaultReceiptsFileName)
	if got != want {
		t.Fatalf("ResolveReceiptsPath default = %q, want %q", got, want)
	}

	relGot, err := ResolveReceiptsPath(root, filepath.Join("custom", "receipts.jsonl"))
	if err != nil {
		t.Fatalf("ResolveReceiptsPath relative err = %v", err)
	}
	if relGot != filepath.Join(root, "custom", "receipts.jsonl") {
		t.Fatalf("ResolveReceiptsPath relative = %q", relGot)
	}

	absOverride := filepath.Join(root, "abs", "receipts.jsonl")
	absGot, err := ResolveReceiptsPath(root, absOverride)
	if err != nil || absGot != absOverride {
		t.Fatalf("ResolveReceiptsPath abs = (%q, %v), want (%q, nil)", absGot, err, absOverride)
	}

	if _, err := ResolveReceiptsPath(root, "../escape.jsonl"); !errors.Is(err, ErrInvalidReceiptPath) {
		t.Fatalf("expected ErrInvalidReceiptPath for traversal, got %v", err)
	}
	if _, err := ResolveReceiptsPath(root, "bad\x00.jsonl"); !errors.Is(err, ErrInvalidReceiptPath) {
		t.Fatalf("expected ErrInvalidReceiptPath for NUL byte, got %v", err)
	}
}

func TestDeliveryReceiptStore_ConcurrentAccessRaceFree(t *testing.T) {
	t.Parallel()

	store, err := NewDeliveryReceiptStore(DeliveryReceiptStoreConfig{Capacity: 64})
	if err != nil {
		t.Fatalf("NewDeliveryReceiptStore err = %v", err)
	}

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerID := w
		goroutinelabels.NewGoroutine("receipts_test_worker", "exercise concurrent DeliveryReceiptStore access").
			WithWaitGroup(&wg).
			StartSimple(func() {
				for i := 0; i < perWorker; i++ {
					id := fmt.Sprintf("ext:slack:w%d-i%d", workerID, i)
					_, _ = store.Record(DeliveryReceipt{
						InReplyTo: id,
						Channel:   ChannelSlack,
						Status:    DeliveryStatusSent,
						LatencyMs: int64(i + 1),
					})
					// Trigger concurrent duplicate check as well.
					_, _ = store.Record(DeliveryReceipt{
						InReplyTo: id,
						Channel:   ChannelSlack,
						Status:    DeliveryStatusSent,
						LatencyMs: int64(i + 1),
					})
					_, _ = store.Lookup(ChannelSlack, id)
					_ = store.Recent(10)
					_ = store.Metrics().Snapshot()
				}
			})
	}
	wg.Wait()

	if store.Count() > 64 {
		t.Fatalf("bounded capacity violated under concurrency: count=%d", store.Count())
	}
	snap := store.Metrics().Snapshot()
	if snap.Totals.Sent == 0 {
		t.Fatalf("expected recorded deliveries under concurrency, got %+v", snap.Totals)
	}
}
