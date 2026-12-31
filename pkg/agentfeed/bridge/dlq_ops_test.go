package bridge

import (
	"context"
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

type stubReplayAdapter struct {
	ch       Channel
	mu       sync.Mutex
	received []EgressMessage
	failIDs  map[string]error
}

func (s *stubReplayAdapter) Channel() Channel { return s.ch }

func (s *stubReplayAdapter) Send(_ context.Context, msg EgressMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err, fail := s.failIDs[msg.EventID]; fail {
		return err
	}
	s.received = append(s.received, msg)
	return nil
}

func TestRegisteredChannelsAndDefaultEgressRegistry(t *testing.T) {
	ingress := RegisteredChannels()
	if len(ingress) < 5 {
		t.Fatalf("expected >=5 built-in ingress channels, got %v", ingress)
	}
	for i := 1; i < len(ingress); i++ {
		if ingress[i-1] >= ingress[i] {
			t.Fatalf("expected sorted ingress channels, got %v", ingress)
		}
	}
	if DefaultEgressRegistry() == nil {
		t.Fatal("expected non-nil DefaultEgressRegistry")
	}
}

func TestResolveDLQPath(t *testing.T) {
	if got := DefaultDLQPath(""); got != DefaultDLQRelPath {
		t.Fatalf("DefaultDLQPath empty = %q, want %q", got, DefaultDLQRelPath)
	}
	root := t.TempDir()
	got, err := ResolveDLQPath(root, "")
	if err != nil {
		t.Fatalf("ResolveDLQPath default err = %v", err)
	}
	want := filepath.Join(paths.StateDirPath(root), DefaultDLQFeedSubdir, DefaultDLQFileName)
	if got != want {
		t.Fatalf("ResolveDLQPath default = %q, want %q", got, want)
	}

	override := filepath.Join(root, "custom", "dlq.jsonl")
	got, err = ResolveDLQPath(root, override)
	if err != nil {
		t.Fatalf("ResolveDLQPath override err = %v", err)
	}
	if got != override {
		t.Fatalf("ResolveDLQPath override = %q, want %q", got, override)
	}

	if _, err := ResolveDLQPath(root, "bad\x00path.jsonl"); err == nil {
		t.Fatal("expected error for NUL byte in --dlq-path")
	}
}

func TestReadWriteDLQAndMalformedFailClosed(t *testing.T) {
	tmp := t.TempDir()
	dlqPath := filepath.Join(tmp, "nested", "egress_dlq.jsonl")

	// Missing file returns empty slice without error.
	entries, err := ReadDLQ(dlqPath)
	if err != nil {
		t.Fatalf("ReadDLQ missing err = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries for missing file, got %d", len(entries))
	}

	// Empty and NUL path fail closed.
	if _, err := ReadDLQ(""); err == nil {
		t.Fatal("expected error for empty ReadDLQ path")
	}
	if _, err := ReadDLQ("bad\x00path"); err == nil {
		t.Fatal("expected error for NUL ReadDLQ path")
	}
	if err := WriteDLQAtomic("", nil); err == nil {
		t.Fatal("expected error for empty WriteDLQAtomic path")
	}
	if err := WriteDLQAtomic("bad\x00path", nil); err == nil {
		t.Fatal("expected error for NUL WriteDLQAtomic path")
	}

	// Round-trip atomic write and read.
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	seed := []DeadLetterEntry{
		{
			DeadLetteredAt: now,
			Channel:        ChannelSlack,
			Attempts:       4,
			Error:          "upstream 503",
			Message: EgressMessage{
				EventID: "EVT-1",
				Channel: ChannelSlack,
				Target:  "#ops",
				Summary: "build complete",
			},
		},
		{
			DeadLetteredAt: now.Add(time.Minute),
			Channel:        ChannelTeams,
			Attempts:       4,
			Error:          "timeout",
			Message: EgressMessage{
				EventID: "EVT-2",
				Channel: ChannelTeams,
				Target:  "general",
				Summary: "alert",
			},
		},
	}
	if err := WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("WriteDLQAtomic err = %v", err)
	}
	got, err := ReadDLQ(dlqPath)
	if err != nil {
		t.Fatalf("ReadDLQ err = %v", err)
	}
	if len(got) != 2 || got[0].Message.EventID != "EVT-1" || got[1].Message.EventID != "EVT-2" {
		t.Fatalf("unexpected round-trip entries: %+v", got)
	}

	// Malformed JSONL line fails closed with line number.
	corruptPath := filepath.Join(tmp, "corrupt.jsonl")
	corruptBody := "\n{\"channel\":\"slack\",\"attempts\":1,\"error\":\"ok\",\"message\":{\"event_id\":\"EVT-OK\"}}\n{not-valid-json\n"
	if err := fileutil.WriteDurableSecureFile(corruptPath, []byte(corruptBody)); err != nil {
		t.Fatalf("seed corrupt file: %v", err)
	}
	if _, err := ReadDLQ(corruptPath); err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("expected fail-closed line 3 error, got %v", err)
	}
}

func TestFilterDLQEntries(t *testing.T) {
	entries := []DeadLetterEntry{
		{Channel: ChannelSlack, Message: EgressMessage{EventID: "1"}},
		{Channel: ChannelTeams, Message: EgressMessage{EventID: "2"}},
		{Channel: ChannelSlack, Message: EgressMessage{EventID: "3"}},
	}

	slackOnly := FilterDLQEntries(entries, Channel(" SLACK "), 0)
	if len(slackOnly) != 2 {
		t.Fatalf("expected 2 slack entries, got %d", len(slackOnly))
	}
	limited := FilterDLQEntries(entries, ChannelSlack, 1)
	if len(limited) != 1 || limited[0].Message.EventID != "1" {
		t.Fatalf("expected 1 limited entry (EVT 1), got %+v", limited)
	}
}

func TestRedactStringAndDeadLetterEntries(t *testing.T) {
	if RedactString("") != "" {
		t.Fatal("expected empty string unchanged")
	}

	secretBearer := "synthetic-bearer-val-999"
	secretQuery := "synthetic-query-tok-888"
	secretWebhookSeg := "T00000000/B00000000/SYNTHETICSECRETSEG"
	secretPass := "synthetic-pass-777"
	secretMeta := "synthetic-meta-secret-666"

	entry := DeadLetterEntry{
		Channel:  ChannelSlack,
		Attempts: 3,
		Error:    "POST https://user:" + secretPass + "@hooks.example.com/services/" + secretWebhookSeg + "?token=" + secretQuery + " failed: Authorization: Bearer " + secretBearer,
		Message: EgressMessage{
			EventID:   "EVT-REDACT",
			Channel:   ChannelSlack,
			Target:    "https://hooks.example.com/webhooks/" + secretWebhookSeg,
			Recipient: "ops",
			Summary:   "api_key=" + secretMeta,
			Body:      "delivery failed",
			Metadata: map[string]string{
				"bot_token": secretMeta,
				"note":      "Bearer " + secretBearer,
				"safe_key":  "safe_value",
			},
		},
	}

	redacted := RedactDeadLetterEntries([]DeadLetterEntry{entry})
	if len(redacted) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(redacted))
	}
	r := redacted[0]

	leaks := []string{secretBearer, secretQuery, secretWebhookSeg, secretPass, secretMeta}
	checkFields := []string{
		r.Error,
		r.Message.Target,
		r.Message.Summary,
		r.Message.Body,
		r.Message.Metadata["bot_token"],
		r.Message.Metadata["note"],
	}
	for _, field := range checkFields {
		for _, secret := range leaks {
			if strings.Contains(field, secret) {
				t.Fatalf("secret %q leaked in field %q", secret, field)
			}
		}
	}
	if r.Message.Metadata["bot_token"] != RedactedValue {
		t.Fatalf("expected bot_token=%q, got %q", RedactedValue, r.Message.Metadata["bot_token"])
	}
	if r.Message.Metadata["safe_key"] != "safe_value" {
		t.Fatalf("expected safe_key preserved, got %q", r.Message.Metadata["safe_key"])
	}
}

func TestInspectBridgeStatus(t *testing.T) {
	tmp := t.TempDir()
	dlqPath := filepath.Join(tmp, "egress_dlq.jsonl")
	reg := NewEgressRegistry()
	if err := reg.Register(&stubReplayAdapter{ch: ChannelSlack}); err != nil {
		t.Fatalf("register: %v", err)
	}

	// Missing DLQ is healthy.
	st := InspectBridgeStatus(dlqPath, reg)
	if !st.Healthy || !st.CredentialsRedacted || st.DLQExists || st.DLQCount != 0 {
		t.Fatalf("unexpected status for missing DLQ: %+v", st)
	}
	if len(st.EgressChannels) != 1 || st.EgressChannels[0] != ChannelSlack {
		t.Fatalf("unexpected egress channels: %v", st.EgressChannels)
	}

	// Populated DLQ counts per channel.
	seed := []DeadLetterEntry{
		{Channel: ChannelSlack, Attempts: 2, Error: "err1", Message: EgressMessage{EventID: "1"}},
		{Channel: ChannelSlack, Attempts: 2, Error: "err2", Message: EgressMessage{EventID: "2"}},
		{Channel: ChannelTeams, Attempts: 2, Error: "err3", Message: EgressMessage{EventID: "3"}},
	}
	if err := WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("write dlq: %v", err)
	}
	st = InspectBridgeStatus(dlqPath, reg)
	if !st.Healthy || !st.DLQExists || st.DLQCount != 3 || st.DLQByChannel[ChannelSlack] != 2 || st.DLQByChannel[ChannelTeams] != 1 {
		t.Fatalf("unexpected populated status: %+v", st)
	}

	// Corrupt DLQ marks Healthy=false with redacted DLQError.
	if err := fileutil.WriteDurableSecureFile(dlqPath, []byte("{corrupt\n")); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	st = InspectBridgeStatus(dlqPath, nil)
	if st.Healthy || st.DLQError == "" {
		t.Fatalf("expected unhealthy status on corrupt DLQ: %+v", st)
	}
}

// Acceptance evidence for BLI-1797584612150166000-18208ad6: F-REL-005 atomic DLQ replay rewrite.
func TestReplayDLQ_DryRunAndAtomicRewrite(t *testing.T) {
	tmp := t.TempDir()
	dlqPath := filepath.Join(tmp, "egress_dlq.jsonl")
	now := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)

	seed := []DeadLetterEntry{
		{
			DeadLetteredAt: now,
			Channel:        ChannelSlack,
			Attempts:       3,
			Error:          "503",
			Message:        EgressMessage{EventID: "EVT-OK", Summary: "hello"},
		},
		{
			DeadLetteredAt: now,
			Channel:        ChannelSlack,
			Attempts:       3,
			Error:          "503",
			Message:        EgressMessage{EventID: "EVT-FAIL", Channel: ChannelSlack, Summary: "still failing"},
		},
		{
			DeadLetteredAt: now,
			Channel:        ChannelTeams,
			Attempts:       2,
			Error:          "timeout",
			Message:        EgressMessage{EventID: "EVT-TEAMS", Channel: ChannelTeams, Summary: "other channel"},
		},
	}
	if err := WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("seed dlq: %v", err)
	}

	reg := NewEgressRegistry()
	slackAdapter := &stubReplayAdapter{
		ch: ChannelSlack,
		failIDs: map[string]error{
			"EVT-FAIL": errors.New("upstream rejected Bearer synthetic-secret-123"),
		},
	}
	if err := reg.Register(slackAdapter); err != nil {
		t.Fatalf("register slack: %v", err)
	}

	// 1. Dry-run previews without invoking adapter or mutating disk.
	dryRes, err := ReplayDLQ(context.Background(), DLQReplayOptions{
		DLQPath:  dlqPath,
		Channel:  ChannelSlack,
		DryRun:   true,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("ReplayDLQ dry-run err = %v", err)
	}
	if !dryRes.DryRun || dryRes.Total != 2 || dryRes.Replayed != 0 || dryRes.Remaining != 3 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if len(slackAdapter.received) != 0 {
		t.Fatalf("dry-run must not invoke adapter, got %d calls", len(slackAdapter.received))
	}

	// 2. Live replay for slack only: EVT-OK succeeds, EVT-FAIL stays with incremented attempts & redacted error, EVT-TEAMS untouched.
	res, err := ReplayDLQ(nilContext, DLQReplayOptions{
		DLQPath:  dlqPath,
		Channel:  ChannelSlack,
		DryRun:   false,
		Registry: reg,
		Now:      func() time.Time { return now.Add(5 * time.Minute) },
	})
	if err != nil {
		t.Fatalf("ReplayDLQ live err = %v", err)
	}
	if res.DryRun || res.Total != 2 || res.Replayed != 1 || res.Failed != 1 || res.Remaining != 2 {
		t.Fatalf("unexpected live replay result: %+v", res)
	}
	if len(res.Errors) != 1 || strings.Contains(res.Errors[0], "synthetic-secret-123") {
		t.Fatalf("expected redacted replay error, got %v", res.Errors)
	}

	// Verify atomic rewrite on disk.
	after, err := ReadDLQ(dlqPath)
	if err != nil {
		t.Fatalf("ReadDLQ after replay err = %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("expected 2 remaining entries on disk, got %d", len(after))
	}
	if after[0].Message.EventID != "EVT-FAIL" || after[0].Attempts != 4 || strings.Contains(after[0].Error, "synthetic-secret-123") {
		t.Fatalf("unexpected remaining failed entry: %+v", after[0])
	}
	if after[1].Message.EventID != "EVT-TEAMS" || after[1].Attempts != 2 {
		t.Fatalf("expected untouched teams entry, got %+v", after[1])
	}
}

type blockingReplayAdapter struct {
	ch     Channel
	onSend func(msg EgressMessage) error
}

func (b *blockingReplayAdapter) Channel() Channel { return b.ch }

func (b *blockingReplayAdapter) Send(_ context.Context, msg EgressMessage) error {
	return b.onSend(msg)
}

func TestReplayDLQ_ConcurrentEgressRouterPreservesNewDeadLetters(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	dlqPath := filepath.Join(tmp, DefaultDLQFileName)
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	seed := []DeadLetterEntry{
		{
			DeadLetteredAt: now,
			Channel:        ChannelSlack,
			Attempts:       2,
			Error:          "seed-err-1",
			Message:        EgressMessage{EventID: "EVT-SEED-OK", Channel: ChannelSlack, Summary: "will succeed"},
		},
		{
			DeadLetteredAt: now,
			Channel:        ChannelSlack,
			Attempts:       2,
			Error:          "seed-err-2",
			Message:        EgressMessage{EventID: "EVT-SEED-FAIL", Channel: ChannelSlack, Summary: "will fail"},
		},
		{
			DeadLetteredAt: now,
			Channel:        ChannelTeams,
			Attempts:       1,
			Error:          "seed-teams",
			Message:        EgressMessage{EventID: "EVT-SEED-TEAMS", Channel: ChannelTeams, Summary: "untouched"},
		},
	}
	if err := WriteDLQAtomic(dlqPath, seed); err != nil {
		t.Fatalf("WriteDLQAtomic seed: %v", err)
	}

	replayEntered := make(chan struct{})
	releaseReplay := make(chan struct{})
	var enteredOnce sync.Once

	replayReg := NewEgressRegistry()
	if err := replayReg.Register(&blockingReplayAdapter{
		ch: ChannelSlack,
		onSend: func(msg EgressMessage) error {
			enteredOnce.Do(func() { close(replayEntered) })
			<-releaseReplay
			if msg.EventID == "EVT-SEED-FAIL" {
				return errors.New("still failing")
			}
			return nil
		},
	}); err != nil {
		t.Fatalf("register replay adapter: %v", err)
	}

	failReg := NewEgressRegistry()
	if err := failReg.Register(&blockingReplayAdapter{
		ch: ChannelSlack,
		onSend: func(_ EgressMessage) error {
			return errors.New("downstream unavailable")
		},
	}); err != nil {
		t.Fatalf("register fail adapter: %v", err)
	}

	var (
		replayRes DLQReplayResult
		replayErr error
		replayWG  sync.WaitGroup
	)
	goroutinelabels.NewGoroutine("test_dlq_replay", "run ReplayDLQ concurrently with egress writes").
		WithWaitGroup(&replayWG).
		StartSimple(func() {
			replayRes, replayErr = ReplayDLQ(context.Background(), DLQReplayOptions{
				DLQPath:  dlqPath,
				Channel:  ChannelSlack,
				Registry: replayReg,
				Now:      func() time.Time { return now.Add(time.Minute) },
			})
		})

	<-replayEntered

	// While ReplayDLQ is in flight between snapshot and merge-write, multiple independent
	// EgressRouter instances concurrently dead-letter new entries to the same dlqPath.
	const concurrentWriters = 8
	var writerWG sync.WaitGroup
	for i := 0; i < concurrentWriters; i++ {
		idx := i
		goroutinelabels.NewGoroutine("test_dlq_writer", "concurrently persist dead letter during replay").
			WithWaitGroup(&writerWG).
			StartSimple(func() {
				router := NewEgressRouter(EgressRouterConfig{
					Registry:       failReg,
					DisableRetries: true,
					DLQPath:        dlqPath,
					Now:            func() time.Time { return now.Add(2 * time.Minute) },
				})
				_ = router.Dispatch(context.Background(), EgressMessage{
					EventID: fmt.Sprintf("EVT-NEW-%d", idx),
					Channel: ChannelSlack,
					Summary: "concurrent dead letter",
				})
			})
	}
	writerWG.Wait()
	close(releaseReplay)
	replayWG.Wait()

	if replayErr != nil {
		t.Fatalf("ReplayDLQ failed: %v", replayErr)
	}
	if replayRes.Replayed != 1 || replayRes.Failed != 1 {
		t.Fatalf("unexpected replay counters: %+v", replayRes)
	}

	after, err := ReadDLQ(dlqPath)
	if err != nil {
		t.Fatalf("ReadDLQ after concurrent replay+writes: %v", err)
	}
	wantCount := 2 + concurrentWriters // EVT-SEED-FAIL + EVT-SEED-TEAMS + all concurrent writers
	if len(after) != wantCount || replayRes.Remaining != wantCount {
		t.Fatalf("expected %d DLQ entries preserved (res.Remaining=%d), got %d: %+v", wantCount, replayRes.Remaining, len(after), after)
	}

	seen := make(map[string]int, len(after))
	for _, entry := range after {
		seen[entry.Message.EventID]++
	}
	if seen["EVT-SEED-OK"] != 0 {
		t.Fatalf("expected EVT-SEED-OK removed after successful replay, got %+v", seen)
	}
	if seen["EVT-SEED-FAIL"] != 1 || seen["EVT-SEED-TEAMS"] != 1 {
		t.Fatalf("expected EVT-SEED-FAIL and EVT-SEED-TEAMS preserved, got %+v", seen)
	}
	for i := 0; i < concurrentWriters; i++ {
		id := fmt.Sprintf("EVT-NEW-%d", i)
		if seen[id] != 1 {
			t.Fatalf("expected concurrent dead letter %s preserved once, got %d (all=%+v)", id, seen[id], seen)
		}
	}
}

func TestReplayDLQ_EdgeAndErrorPaths(t *testing.T) {
	tmp := t.TempDir()
	missingPath := filepath.Join(tmp, "missing.jsonl")
	res, err := ReplayDLQ(context.TODO(), DLQReplayOptions{DLQPath: missingPath})
	if err != nil || res.Total != 0 || res.Remaining != 0 {
		t.Fatalf("missing DLQ replay = (%+v, %v), want zero/nil", res, err)
	}

	if _, err := ReplayDLQ(context.Background(), DLQReplayOptions{DLQPath: ""}); err == nil {
		t.Fatal("expected error for empty DLQPath")
	}

	badPath := filepath.Join(tmp, "bad.jsonl")
	if err := fileutil.WriteDurableSecureFile(badPath, []byte("{bad-json\n")); err != nil {
		t.Fatalf("seed bad dlq: %v", err)
	}
	if _, err := ReplayDLQ(context.Background(), DLQReplayOptions{DLQPath: badPath}); err == nil {
		t.Fatal("expected error for malformed DLQ")
	}

	// Nil Registry and Now fall back to defaults; unknown channel fails dispatch and updates entry.
	fallbackPath := filepath.Join(tmp, "fallback.jsonl")
	seed := []DeadLetterEntry{{Channel: Channel("unregistered-ch"), Attempts: 1, Message: EgressMessage{EventID: "EVT-UNK", Channel: Channel("unregistered-ch"), Summary: "s"}}}
	if err := WriteDLQAtomic(fallbackPath, seed); err != nil {
		t.Fatalf("WriteDLQAtomic: %v", err)
	}
	res, err = ReplayDLQ(context.Background(), DLQReplayOptions{DLQPath: fallbackPath})
	if err != nil || res.Failed != 1 || res.Remaining != 1 {
		t.Fatalf("fallback replay = (%+v, %v), want Failed=1 Remaining=1", res, err)
	}

	// Parent path is a regular file -> EnsureDir fails in write/append/lock.
	blockingFile := filepath.Join(tmp, "not-a-dir")
	if err := fileutil.WriteDurableSecureFile(blockingFile, []byte("x")); err != nil {
		t.Fatalf("seed blocking file: %v", err)
	}
	blockedTarget := filepath.Join(blockingFile, "dlq.jsonl")
	for _, fnErr := range []error{
		WriteDLQAtomic(blockedTarget, seed),
		writeDLQAtomicLocked(blockedTarget, seed),
		appendDLQEntryLocked(blockedTarget, []byte("{}\n")),
	} {
		if fnErr == nil {
			t.Fatal("expected EnsureDir error when parent is a regular file")
		}
	}
}

func TestMergeReplayedDLQ_NonPrefixFallback(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	okEntry := DeadLetterEntry{Channel: ChannelSlack, Message: EgressMessage{EventID: "OK"}}
	failEntry := DeadLetterEntry{Channel: ChannelSlack, Attempts: 1, Message: EgressMessage{EventID: "FAIL"}}
	updatedFail := DeadLetterEntry{Channel: ChannelSlack, Attempts: 2, DeadLetteredAt: now, Message: EgressMessage{EventID: "FAIL"}}
	extraEntry := DeadLetterEntry{Channel: ChannelTeams, Message: EgressMessage{EventID: "EXTRA"}}

	// Mismatched line at index 0 triggers non-prefix fallback branch.
	snapshotRaw := []string{"raw-ok", "raw-fail"}
	currentRaw := []string{"raw-extra", "raw-ok", "raw-fail"}
	current := []DeadLetterEntry{extraEntry, okEntry, failEntry}
	merged := mergeReplayedDLQ(
		snapshotRaw,
		[]DeadLetterEntry{failEntry},
		map[string]int{"raw-ok": 1},
		map[string][]DeadLetterEntry{"raw-fail": {updatedFail}},
		current,
		currentRaw,
	)
	if len(merged) != 2 || merged[0].Message.EventID != "EXTRA" || merged[1].Attempts != 2 {
		t.Fatalf("unexpected merged fallback: %+v", merged)
	}
	if hasExactPrefix([]string{"a"}, []string{"a", "b"}) {
		t.Fatal("expected hasExactPrefix=false when current is shorter than snapshot")
	}
}
