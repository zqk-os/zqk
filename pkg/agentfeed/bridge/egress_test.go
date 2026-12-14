package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubEgressAdapter struct {
	ch   Channel
	send func(ctx context.Context, msg EgressMessage) error
}

func (s *stubEgressAdapter) Channel() Channel { return s.ch }

func (s *stubEgressAdapter) Send(ctx context.Context, msg EgressMessage) error {
	if s.send != nil {
		return s.send(ctx, msg)
	}
	return nil
}

func TestEgressRegistry_Invariants(t *testing.T) {
	reg := NewEgressRegistry()

	if err := reg.Register(nil); err == nil {
		t.Fatal("expected error for nil adapter")
	}
	if err := reg.Register(&stubEgressAdapter{ch: "   "}); err == nil {
		t.Fatal("expected error for empty channel")
	}
	if _, err := reg.Lookup(""); err == nil {
		t.Fatal("expected error for empty lookup channel")
	}
	if _, err := reg.Lookup("missing"); err == nil {
		t.Fatal("expected error for unknown channel")
	}
	if reg.Unregister("") {
		t.Fatal("expected false unregistering empty channel")
	}
	if reg.Unregister("missing") {
		t.Fatal("expected false unregistering unknown channel")
	}

	slack := &stubEgressAdapter{ch: " Slack "}
	teams := &stubEgressAdapter{ch: ChannelTeams}
	if err := reg.Register(teams); err != nil {
		t.Fatalf("register teams: %v", err)
	}
	if err := reg.Register(slack); err != nil {
		t.Fatalf("register slack: %v", err)
	}
	if err := reg.Register(&stubEgressAdapter{ch: "SLACK"}); err == nil {
		t.Fatal("expected duplicate channel error")
	}

	got, err := reg.Lookup("  SLACK ")
	if err != nil {
		t.Fatalf("lookup slack: %v", err)
	}
	if got != slack {
		t.Fatalf("unexpected adapter instance: %v", got)
	}

	channels := reg.ListChannels()
	if len(channels) != 2 || channels[0] != ChannelSlack || channels[1] != ChannelTeams {
		t.Fatalf("expected sorted [slack teams], got %v", channels)
	}

	if !reg.Unregister("SLACK") {
		t.Fatal("expected true unregistering slack")
	}
	if _, err := reg.Lookup(ChannelSlack); err == nil {
		t.Fatal("expected error after unregister")
	}

	// Zero-value registry initializes lazily on Register.
	var zeroReg EgressRegistry
	if err := zeroReg.Register(&stubEgressAdapter{ch: ChannelGeneric}); err != nil {
		t.Fatalf("zero-value registry register: %v", err)
	}
}

func TestEgressRegistry_PackageHelpers(t *testing.T) {
	ch := Channel("test_pkg_egress_channel")
	t.Cleanup(func() { UnregisterEgress(ch) })

	adapter := &stubEgressAdapter{ch: ch}
	if err := RegisterEgress(adapter); err != nil {
		t.Fatalf("RegisterEgress: %v", err)
	}
	got, err := LookupEgress(ch)
	if err != nil {
		t.Fatalf("LookupEgress: %v", err)
	}
	if got != adapter {
		t.Fatalf("unexpected adapter: %v", got)
	}

	found := false
	for _, c := range ListEgressChannels() {
		if c == ch {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected %q in ListEgressChannels()", ch)
	}

	if !UnregisterEgress(ch) {
		t.Fatal("expected UnregisterEgress to return true")
	}
	if _, err := LookupEgress(ch); err == nil {
		t.Fatal("expected error after UnregisterEgress")
	}
}

func TestEgressRouter_SingleDispatchAndDefaults(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	var received EgressMessage
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelSlack,
		send: func(_ context.Context, msg EgressMessage) error {
			received = msg
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	fixedNow := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
	router := NewEgressRouter(EgressRouterConfig{
		Registry: reg,
		Now:      func() time.Time { return fixedNow },
	})

	msg := EgressMessage{
		EventID:   "evt-1",
		Channel:   "  SLACK ",
		Target:    "#ops",
		Recipient: "@alice",
		AgentID:   "tpm",
		EventType: "status",
		Summary:   "build green",
		Body:      "all checks passed",
		Metadata:  map[string]string{"plan": "PRI-1"},
	}
	if err := router.Dispatch(context.Background(), msg); err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if received.Channel != ChannelSlack {
		t.Fatalf("expected normalized channel %q, got %q", ChannelSlack, received.Channel)
	}
	if !received.Timestamp.Equal(fixedNow) {
		t.Fatalf("expected default timestamp %v, got %v", fixedNow, received.Timestamp)
	}
	if received.EventID != "evt-1" || received.Target != "#ops" || received.Recipient != "@alice" {
		t.Fatalf("unexpected received message: %+v", received)
	}

	// Nil context is handled safely.
	//nolint:staticcheck // intentionally verifying nil-context guard
	if err := router.Dispatch(nil, msg); err != nil {
		t.Fatalf("Dispatch with nil ctx failed: %v", err)
	}

	m := router.Metrics()
	if m.Sent != 2 || m.Retried != 0 || m.DeadLettered != 0 || m.DroppedUnknownChannel != 0 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestEgressRouter_UnknownChannelFailClosed(t *testing.T) {
	t.Parallel()

	router := NewEgressRouter(EgressRouterConfig{
		Registry: NewEgressRegistry(),
	})

	if err := router.Dispatch(context.Background(), EgressMessage{EventID: "e1", Channel: ""}); err == nil {
		t.Fatal("expected error for missing channel")
	}
	if err := router.Dispatch(context.Background(), EgressMessage{EventID: "e2", Channel: ChannelSignal}); err == nil {
		t.Fatal("expected error for unregistered channel")
	}

	m := router.Metrics()
	if m.DroppedUnknownChannel != 2 || m.Sent != 0 || m.DeadLettered != 0 || m.Retried != 0 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestEgressRouter_TransientErrorRetryThenSuccess(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	var attempts atomic.Int32
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelTeams,
		send: func(_ context.Context, _ EgressMessage) error {
			if attempts.Add(1) < 3 {
				return errors.New("temporary 503")
			}
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	dlqPath := filepath.Join(t.TempDir(), "dlq.jsonl")
	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		MaxRetries:     3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     5 * time.Millisecond,
		DLQPath:        dlqPath,
	})

	err := router.Dispatch(context.Background(), EgressMessage{
		EventID:   "evt-retry",
		Channel:   ChannelTeams,
		EventType: "ask",
		Summary:   "need approval",
	})
	if err != nil {
		t.Fatalf("expected eventual success, got: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	if fileutil.Exists(dlqPath) {
		t.Fatal("expected no DLQ file on eventual success")
	}

	m := router.Metrics()
	if m.Sent != 1 || m.Retried != 2 || m.DeadLettered != 0 || m.DroppedUnknownChannel != 0 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestEgressRouter_PermanentErrorPersistsToAtomicDLQ(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	var attempts atomic.Int32
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelTelegram,
		send: func(_ context.Context, _ EgressMessage) error {
			attempts.Add(1)
			return errors.New("permanent 403 forbidden")
		},
	}); err != nil {
		t.Fatal(err)
	}

	dlqPath := filepath.Join(t.TempDir(), "nested", "egress_dlq.jsonl")
	fixedNow := time.Date(2026, 12, 14, 17, 15, 0, 0, time.UTC)
	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		MaxRetries:     2,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		DLQPath:        dlqPath,
		Now:            func() time.Time { return fixedNow },
	})

	msg1 := EgressMessage{
		EventID:   "evt-perm-1",
		Channel:   ChannelTelegram,
		Target:    "-100999",
		EventType: "gate",
		Summary:   "gate blocked",
	}
	err := router.Dispatch(context.Background(), msg1)
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}
	if !strings.Contains(err.Error(), "permanent 403 forbidden") {
		t.Fatalf("expected wrapped adapter error, got: %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 total attempts (1 initial + 2 retries), got %d", attempts.Load())
	}

	// Second permanent failure appends cleanly to existing JSONL file.
	msg2 := EgressMessage{
		EventID:   "evt-perm-2",
		Channel:   ChannelTelegram,
		Target:    "-100999",
		EventType: "status",
		Summary:   "second failure",
	}
	if err := router.Dispatch(context.Background(), msg2); err == nil {
		t.Fatal("expected second dispatch to fail")
	}

	raw, err := fileutil.ReadFile(dlqPath)
	if err != nil {
		t.Fatalf("read DLQ: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 DLQ lines, got %d: %s", len(lines), string(raw))
	}

	var e1, e2 DeadLetterEntry
	if err := json.Unmarshal([]byte(lines[0]), &e1); err != nil {
		t.Fatalf("unmarshal line 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &e2); err != nil {
		t.Fatalf("unmarshal line 2: %v", err)
	}
	if e1.Message.EventID != "evt-perm-1" || e1.Attempts != 3 || e1.Channel != ChannelTelegram || !e1.DeadLetteredAt.Equal(fixedNow) {
		t.Fatalf("unexpected DLQ entry 1: %+v", e1)
	}
	if e2.Message.EventID != "evt-perm-2" || e2.Attempts != 3 {
		t.Fatalf("unexpected DLQ entry 2: %+v", e2)
	}

	m := router.Metrics()
	if m.Sent != 0 || m.Retried != 4 || m.DeadLettered != 2 || m.DroppedUnknownChannel != 0 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestEgressRouter_DisableRetriesAndDLQWriteError(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	var attempts atomic.Int32
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelGeneric,
		send: func(_ context.Context, _ EgressMessage) error {
			attempts.Add(1)
			return errors.New("boom")
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Point DLQPath to an existing directory to force a DLQ write error.
	dirAsFile := t.TempDir()
	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
		DLQPath:        dirAsFile,
	})

	err := router.Dispatch(context.Background(), EgressMessage{EventID: "e-no-retry", Channel: ChannelGeneric})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "dlq persist error") {
		t.Fatalf("expected dlq persist error in message, got: %v", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("expected exactly 1 attempt with DisableRetries, got %d", attempts.Load())
	}
	if m := router.Metrics(); m.Retried != 0 || m.DeadLettered != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestEgressRouter_ContextCancellationMidRetry(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	firstFailed := make(chan struct{})
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelSlack,
		send: func(_ context.Context, _ EgressMessage) error {
			select {
			case <-firstFailed:
			default:
				close(firstFailed)
			}
			return errors.New("transient timeout")
		},
	}); err != nil {
		t.Fatal(err)
	}

	dlqPath := filepath.Join(t.TempDir(), "cancel_dlq.jsonl")
	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		MaxRetries:     5,
		InitialBackoff: 5 * time.Second,
		MaxBackoff:     10 * time.Second,
		DLQPath:        dlqPath,
	})

	ctx, cancel := context.WithCancel(context.Background())
	goroutinelabels.NewGoroutine("test_egress_cancel", "cancel egress dispatch after first attempt").
		StartSimple(func() {
			<-firstFailed
			cancel()
		})

	start := time.Now()
	err := router.Dispatch(ctx, EgressMessage{EventID: "evt-cancel", Channel: ChannelSlack})
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("expected prompt cancellation, took %v", elapsed)
	}
	if fileutil.Exists(dlqPath) {
		t.Fatal("cancelled dispatch must not write to DLQ")
	}
	if m := router.Metrics(); m.DeadLettered != 0 || m.Sent != 0 {
		t.Fatalf("unexpected metrics on cancel: %+v", m)
	}

	// Pre-cancelled context does not invoke adapter.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if err := router.Dispatch(preCtx, EgressMessage{EventID: "evt-pre", Channel: ChannelSlack}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for pre-cancelled ctx, got %v", err)
	}
}

func TestEgressRouter_FanOutAndBatch(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	var slackCount, teamsCount atomic.Int32
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelSlack,
		send: func(_ context.Context, msg EgressMessage) error {
			// Mutate metadata to ensure fan-out cloned it safely.
			if msg.Metadata != nil {
				msg.Metadata["mutated"] = "slack"
			}
			slackCount.Add(1)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelTeams,
		send: func(_ context.Context, msg EgressMessage) error {
			if msg.Metadata != nil {
				msg.Metadata["mutated"] = "teams"
			}
			teamsCount.Add(1)
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
	})

	// Empty FanOut / DispatchBatch
	if got := router.FanOut(context.Background(), EgressMessage{}, nil); len(got) != 0 {
		t.Fatalf("expected empty map for empty channels, got %v", got)
	}
	if got := router.DispatchBatch(context.Background(), nil); len(got) != 0 {
		t.Fatalf("expected empty slice for empty batch, got %v", got)
	}

	baseMsg := EgressMessage{
		EventID:   "evt-fanout",
		EventType: "gate",
		Summary:   "release gate ready",
		Metadata:  map[string]string{"orig": "yes"},
	}
	results := router.FanOut(context.Background(), baseMsg, []Channel{
		ChannelSlack,
		" SLACK ", // duplicate should be deduplicated
		ChannelTeams,
		ChannelSignal, // unregistered
	})
	if len(results) != 3 {
		t.Fatalf("expected 3 unique channel results, got %d: %v", len(results), results)
	}
	if results[ChannelSlack] != nil || results[ChannelTeams] != nil {
		t.Fatalf("expected slack and teams to succeed: %v", results)
	}
	if results[ChannelSignal] == nil {
		t.Fatal("expected signal to fail as unknown channel")
	}
	if slackCount.Load() != 1 || teamsCount.Load() != 1 {
		t.Fatalf("expected deduplicated sends (1 each), got slack=%d teams=%d", slackCount.Load(), teamsCount.Load())
	}
	if _, mutated := baseMsg.Metadata["mutated"]; mutated {
		t.Fatal("original message metadata was mutated during FanOut")
	}

	batchErrs := router.DispatchBatch(context.Background(), []EgressMessage{
		{EventID: "b1", Channel: ChannelSlack},
		{EventID: "b2", Channel: ChannelSignal},
	})
	if len(batchErrs) != 2 || batchErrs[0] != nil || batchErrs[1] == nil {
		t.Fatalf("unexpected batch errors: %v", batchErrs)
	}
}

func TestEgressRouter_BackoffBounds(t *testing.T) {
	t.Parallel()

	router := NewEgressRouter(EgressRouterConfig{
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     5 * time.Millisecond, // clamped up to InitialBackoff
	})
	if got := router.backoffForAttempt(0); got != 10*time.Millisecond {
		t.Fatalf("expected 10ms, got %v", got)
	}

	router2 := NewEgressRouter(EgressRouterConfig{
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     35 * time.Millisecond,
	})
	expected := []time.Duration{
		10 * time.Millisecond,
		20 * time.Millisecond,
		35 * time.Millisecond,
		35 * time.Millisecond,
	}
	for i, want := range expected {
		if got := router2.backoffForAttempt(i); got != want {
			t.Fatalf("attempt %d: want %v, got %v", i, want, got)
		}
	}
	// Overflow safety on huge attempt number.
	if got := router2.backoffForAttempt(100); got != 35*time.Millisecond {
		t.Fatalf("huge attempt: want 35ms, got %v", got)
	}
}

func TestEgressRouter_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	reg := NewEgressRegistry()
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelSlack,
		send: func(_ context.Context, _ EgressMessage) error {
			return nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&stubEgressAdapter{
		ch: ChannelTeams,
		send: func(_ context.Context, _ EgressMessage) error {
			return errors.New("always fails")
		},
	}); err != nil {
		t.Fatal(err)
	}

	dlqPath := filepath.Join(t.TempDir(), "concurrent_dlq.jsonl")
	// Pre-seed a line without trailing newline to verify newline repair under concurrency.
	if err := fileutil.WriteStandardFile(dlqPath, []byte(`{"channel":"seed","attempts":1,"error":"seed"}`)); err != nil {
		t.Fatal(err)
	}

	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		MaxRetries:     1,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     2 * time.Millisecond,
		DLQPath:        dlqPath,
	})

	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("test_egress_worker", "concurrent egress dispatch test").
			WithWaitGroup(&wg).
			StartSimple(func() {
				_ = router.Dispatch(context.Background(), EgressMessage{EventID: "ok", Channel: ChannelSlack})
				_ = router.Dispatch(context.Background(), EgressMessage{EventID: "fail", Channel: ChannelTeams})
				_ = router.Dispatch(context.Background(), EgressMessage{EventID: "unknown", Channel: ChannelSignal})
				_ = reg.ListChannels()
				_ = router.Metrics()
			})
	}
	wg.Wait()

	m := router.Metrics()
	if m.Sent != workers || m.DeadLettered != workers || m.Retried != workers || m.DroppedUnknownChannel != workers {
		t.Fatalf("unexpected concurrent metrics: %+v (want all=%d)", m, workers)
	}

	raw, err := fileutil.ReadFile(dlqPath)
	if err != nil {
		t.Fatalf("read concurrent DLQ: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != workers+1 {
		t.Fatalf("expected %d DLQ lines (1 seed + %d failures), got %d", workers+1, workers, len(lines))
	}
	for idx, line := range lines {
		var entry DeadLetterEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("line %d invalid JSON: %v (%s)", idx, err, line)
		}
	}
}

func TestEgressRouter_TelemetryAccessorsAndReadDLQ(t *testing.T) {
	t.Parallel()

	var nilRouter *EgressRouter
	if got := nilRouter.ListChannels(); got != nil {
		t.Fatalf("nil router ListChannels: expected nil, got %v", got)
	}
	if got := nilRouter.DLQPath(); got != "" {
		t.Fatalf("nil router DLQPath: expected empty, got %q", got)
	}
	if entries, err := nilRouter.ReadDLQ(); err != nil || len(entries) != 0 {
		t.Fatalf("nil router ReadDLQ: expected empty/nil, got %v, %v", entries, err)
	}

	reg := NewEgressRegistry()
	if err := reg.Register(&stubEgressAdapter{ch: ChannelTelegram, send: func(context.Context, EgressMessage) error { return nil }}); err != nil {
		t.Fatalf("register telegram: %v", err)
	}
	if err := reg.Register(&stubEgressAdapter{ch: ChannelSlack, send: func(context.Context, EgressMessage) error { return nil }}); err != nil {
		t.Fatalf("register slack: %v", err)
	}

	missingPath := filepath.Join(t.TempDir(), "missing_dlq.jsonl")
	router := NewEgressRouter(EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
		DLQPath:        missingPath,
	})
	if got := router.DLQPath(); got != missingPath {
		t.Fatalf("DLQPath=%q, want %q", got, missingPath)
	}
	chs := router.ListChannels()
	if len(chs) != 2 || chs[0] != ChannelSlack || chs[1] != ChannelTelegram {
		t.Fatalf("unexpected ListChannels: %v", chs)
	}
	if entries, err := router.ReadDLQ(); err != nil || len(entries) != 0 {
		t.Fatalf("missing file ReadDLQ: expected empty/nil, got %v, %v", entries, err)
	}

	// Valid JSONL with blank lines.
	content := "{\"channel\":\"slack\",\"attempts\":1,\"error\":\"boom\"}\n\n{\"channel\":\"telegram\",\"attempts\":2,\"error\":\"timeout\"}\n"
	if err := fileutil.WriteStandardFile(missingPath, []byte(content)); err != nil {
		t.Fatalf("write DLQ: %v", err)
	}
	entries, err := router.ReadDLQ()
	if err != nil || len(entries) != 2 {
		t.Fatalf("ReadDLQ populated: got len=%d err=%v", len(entries), err)
	}

	// Corrupt JSONL fails closed.
	corruptPath := filepath.Join(t.TempDir(), "corrupt.jsonl")
	if err := fileutil.WriteStandardFile(corruptPath, []byte("{bad-json\n")); err != nil {
		t.Fatalf("write corrupt DLQ: %v", err)
	}
	corruptRouter := NewEgressRouter(EgressRouterConfig{Registry: reg, DLQPath: corruptPath})
	if _, err := corruptRouter.ReadDLQ(); err == nil {
		t.Fatal("expected error reading corrupt JSONL")
	}

	// Unreadable directory path fails closed.
	dirRouter := NewEgressRouter(EgressRouterConfig{Registry: reg, DLQPath: t.TempDir()})
	if _, err := dirRouter.ReadDLQ(); err == nil {
		t.Fatal("expected error reading directory as DLQ file")
	}
}
