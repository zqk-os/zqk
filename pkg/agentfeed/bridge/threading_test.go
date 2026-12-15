package bridge

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

var _ ThreadStore = (*BoundedThreadStore)(nil)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestThreading_ASTAuditorZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := qa.NewASTAuditor()
	violations, err := auditor.AuditFile("threading.go")
	if err != nil {
		t.Fatalf("ASTAuditor.AuditFile(threading.go) failed: %v", err)
	}
	for _, v := range violations {
		t.Errorf("AST violation [%s] line %d: %s (%s)", v.Severity, v.Pos.Line, v.Message, v.Type)
	}
}

func TestBoundedThreadStore_DefaultsAndInvalidConfig(t *testing.T) {
	t.Parallel()

	store, err := NewBoundedThreadStore(ThreadStoreConfig{})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore(default) unexpected error: %v", err)
	}
	stats := store.Stats()
	if stats.MaxEntries != DefaultThreadStoreMaxEntries {
		t.Fatalf("expected default MaxEntries=%d, got %d", DefaultThreadStoreMaxEntries, stats.MaxEntries)
	}
	if store.ttl != DefaultThreadStoreTTL {
		t.Fatalf("expected default TTL=%s, got %s", DefaultThreadStoreTTL, store.ttl)
	}

	if _, err := NewBoundedThreadStore(ThreadStoreConfig{MaxEntries: -1}); !errors.Is(err, ErrInvalidThreadStoreConfig) {
		t.Fatalf("expected ErrInvalidThreadStoreConfig for negative MaxEntries, got %v", err)
	}
	if _, err := NewBoundedThreadStore(ThreadStoreConfig{TTL: -time.Second}); !errors.Is(err, ErrInvalidThreadStoreConfig) {
		t.Fatalf("expected ErrInvalidThreadStoreConfig for negative TTL, got %v", err)
	}
}

func TestBoundedThreadStore_NilReceiverFailClosed(t *testing.T) {
	t.Parallel()

	var store *BoundedThreadStore
	if _, _, err := store.ResolveOrCreate("slack", "1700000000.000100", "C123", "U123", nil); !errors.Is(err, ErrNilThreadStore) {
		t.Fatalf("expected ErrNilThreadStore on ResolveOrCreate, got %v", err)
	}
	if _, _, err := store.LookupByFeedThread("thr-1234", "slack"); !errors.Is(err, ErrNilThreadStore) {
		t.Fatalf("expected ErrNilThreadStore on LookupByFeedThread, got %v", err)
	}
	if _, ok := store.LookupByExternal("slack", "1700000000.000100"); ok {
		t.Fatalf("expected false on nil LookupByExternal")
	}
	if pruned := store.PruneExpired(); pruned != 0 {
		t.Fatalf("expected 0 on nil PruneExpired, got %d", pruned)
	}
	if stats := store.Stats(); stats != (ThreadStoreStats{}) {
		t.Fatalf("expected zero stats on nil store, got %+v", stats)
	}
}

func TestBoundedThreadStore_ResolveOrCreateAndDefensiveMetadataCopy(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC))
	store, err := NewBoundedThreadStore(ThreadStoreConfig{
		MaxEntries: 16,
		TTL:        time.Hour,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	inputMeta := map[string]string{
		"workspace":         "T123",
		"correlation_token": "ok",
		"api_key":           "super-secret-value",
		"Authorization":     "Bearer xyz",
		"signing_secret":    "shh",
		"bad_ctrl":          "val\nwith-newline",
		"   ":               "ignored-blank-key",
	}

	rec1, created, err := store.ResolveOrCreate("  SLACK ", "1700000000.000100", "C001", "U001", inputMeta)
	if err != nil {
		t.Fatalf("ResolveOrCreate failed: %v", err)
	}
	if !created {
		t.Fatalf("expected created=true on first call")
	}
	if rec1.Channel != "slack" {
		t.Fatalf("expected normalized channel 'slack', got %q", rec1.Channel)
	}
	if !strings.HasPrefix(rec1.FeedThreadID, feedThreadIDPrefix) {
		t.Fatalf("expected FeedThreadID with prefix %q, got %q", feedThreadIDPrefix, rec1.FeedThreadID)
	}
	if rec1.ReplyMetadata["workspace"] != "T123" || rec1.ReplyMetadata["correlation_token"] != "ok" {
		t.Fatalf("expected safe metadata preserved, got %+v", rec1.ReplyMetadata)
	}
	for _, forbidden := range []string{"api_key", "Authorization", "signing_secret", "bad_ctrl"} {
		if _, found := rec1.ReplyMetadata[forbidden]; found {
			t.Fatalf("expected sensitive/invalid metadata key %q to be stripped", forbidden)
		}
	}

	// Mutate both caller input and returned record metadata; store must remain unaffected.
	inputMeta["workspace"] = "MUTATED"
	rec1.ReplyMetadata["workspace"] = "MUTATED_RETURN"

	clk.Advance(10 * time.Minute)
	rec2, created, err := store.ResolveOrCreate("slack", "1700000000.000100", "C002", "U002", map[string]string{"reply_mode": "thread"})
	if err != nil {
		t.Fatalf("second ResolveOrCreate failed: %v", err)
	}
	if created {
		t.Fatalf("expected created=false on second call")
	}
	if rec2.FeedThreadID != rec1.FeedThreadID {
		t.Fatalf("expected identical FeedThreadID, got %q vs %q", rec2.FeedThreadID, rec1.FeedThreadID)
	}
	if !rec2.CreatedAt.Equal(rec1.CreatedAt) {
		t.Fatalf("expected CreatedAt preserved: %v vs %v", rec2.CreatedAt, rec1.CreatedAt)
	}
	if !rec2.UpdatedAt.After(rec1.UpdatedAt) || !rec2.ExpiresAt.After(rec1.ExpiresAt) {
		t.Fatalf("expected UpdatedAt and ExpiresAt refreshed")
	}
	if rec2.ExternalChannelID != "C002" || rec2.SenderID != "U002" {
		t.Fatalf("expected optional fields updated, got ch=%q sender=%q", rec2.ExternalChannelID, rec2.SenderID)
	}
	if rec2.ReplyMetadata["workspace"] != "T123" || rec2.ReplyMetadata["reply_mode"] != "thread" {
		t.Fatalf("expected merged defensive metadata, got %+v", rec2.ReplyMetadata)
	}

	// Test refresh when initial entry had nil metadata.
	_, _, err = store.ResolveOrCreate("teams", "reply-1", "", "", nil)
	if err != nil {
		t.Fatalf("ResolveOrCreate nil meta failed: %v", err)
	}
	recTeams, created, err := store.ResolveOrCreate("teams", "reply-1", "", "", map[string]string{"tenant": "t1"})
	if err != nil || created || recTeams.ReplyMetadata["tenant"] != "t1" {
		t.Fatalf("expected metadata initialized on refresh, got rec=%+v created=%v err=%v", recTeams, created, err)
	}

	// Test Clone on nil ReplyMetadata.
	nilMetaClone := (ThreadContext{Channel: "sms", ExternalThreadID: "t1"}).Clone()
	if nilMetaClone.ReplyMetadata != nil {
		t.Fatalf("expected nil ReplyMetadata after Clone")
	}

	// Test all-stripped metadata returns nil.
	recOnlySecrets, _, err := store.ResolveOrCreate("discord", "msg-1", "", "", map[string]string{"secret": "x"})
	if err != nil {
		t.Fatalf("ResolveOrCreate secrets-only meta failed: %v", err)
	}
	if recOnlySecrets.ReplyMetadata != nil {
		t.Fatalf("expected nil ReplyMetadata when all keys stripped, got %+v", recOnlySecrets.ReplyMetadata)
	}
}

func TestBoundedThreadStore_CrossChannelIsolation(t *testing.T) {
	t.Parallel()

	store, err := NewBoundedThreadStore(ThreadStoreConfig{MaxEntries: 16, TTL: time.Hour})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	sharedExternalID := "thread-shared-999"
	slackRec, created1, err := store.ResolveOrCreate("slack", sharedExternalID, "C-slack", "U-slack", map[string]string{"src": "slack"})
	if err != nil || !created1 {
		t.Fatalf("slack ResolveOrCreate failed: created=%v err=%v", created1, err)
	}
	discordRec, created2, err := store.ResolveOrCreate("discord", sharedExternalID, "C-discord", "U-discord", map[string]string{"src": "discord"})
	if err != nil || !created2 {
		t.Fatalf("discord ResolveOrCreate failed: created=%v err=%v", created2, err)
	}

	if slackRec.FeedThreadID == discordRec.FeedThreadID {
		t.Fatalf("cross-channel collision: identical FeedThreadID %q", slackRec.FeedThreadID)
	}

	// Cross-channel forged lookup MUST fail closed and leak zero foreign fields.
	forged, ok, err := store.LookupByFeedThread(slackRec.FeedThreadID, "discord")
	if !errors.Is(err, ErrCrossChannelMismatch) {
		t.Fatalf("expected ErrCrossChannelMismatch, got %v", err)
	}
	if ok {
		t.Fatalf("expected ok=false on cross-channel lookup")
	}
	if forged.FeedThreadID != "" || forged.Channel != "" || forged.ExternalThreadID != "" || forged.ReplyMetadata != nil {
		t.Fatalf("cross-channel lookup leaked foreign thread context: %+v", forged)
	}

	// Matching channel succeeds.
	gotSlack, ok, err := store.LookupByFeedThread(slackRec.FeedThreadID, "SLACK")
	if err != nil || !ok || gotSlack.ExternalChannelID != "C-slack" {
		t.Fatalf("expected valid slack lookup, got rec=%+v ok=%v err=%v", gotSlack, ok, err)
	}

	// External lookup is strictly channel-scoped.
	extDiscord, ok := store.LookupByExternal("discord", sharedExternalID)
	if !ok || extDiscord.FeedThreadID != discordRec.FeedThreadID {
		t.Fatalf("expected discord external lookup match, got rec=%+v ok=%v", extDiscord, ok)
	}
	if _, ok := store.LookupByExternal("teams", sharedExternalID); ok {
		t.Fatalf("expected false for unmapped channel 'teams'")
	}
}

func TestBoundedThreadStore_LRUEvictionOrder(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 12, 15, 2, 0, 0, 0, time.UTC))
	store, err := NewBoundedThreadStore(ThreadStoreConfig{
		MaxEntries: 3,
		TTL:        time.Hour,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	r1, _, err := store.ResolveOrCreate("slack", "t1", "", "", nil)
	if err != nil {
		t.Fatalf("create t1 failed: %v", err)
	}
	r2, _, err := store.ResolveOrCreate("slack", "t2", "", "", nil)
	if err != nil {
		t.Fatalf("create t2 failed: %v", err)
	}
	r3, _, err := store.ResolveOrCreate("slack", "t3", "", "", nil)
	if err != nil {
		t.Fatalf("create t3 failed: %v", err)
	}

	// Touch t1 so t2 becomes the least recently used entry.
	if _, ok := store.LookupByExternal("slack", "t1"); !ok {
		t.Fatalf("expected t1 lookup hit")
	}

	// Insert t4 -> must evict t2 (LRU).
	if _, _, err := store.ResolveOrCreate("slack", "t4", "", "", nil); err != nil {
		t.Fatalf("create t4 failed: %v", err)
	}

	if _, ok := store.LookupByExternal("slack", "t2"); ok {
		t.Fatalf("expected t2 to be evicted")
	}
	if _, ok, err := store.LookupByFeedThread(r2.FeedThreadID, "slack"); err != nil || ok {
		t.Fatalf("expected evicted t2 feed lookup miss without error, got ok=%v err=%v", ok, err)
	}
	if _, ok := store.LookupByExternal("slack", "t1"); !ok {
		t.Fatalf("expected t1 to remain active")
	}
	if _, ok, err := store.LookupByFeedThread(r3.FeedThreadID, "slack"); err != nil || !ok {
		t.Fatalf("expected t3 to remain active, got ok=%v err=%v", ok, err)
	}
	if _, ok, err := store.LookupByFeedThread(r1.FeedThreadID, "slack"); err != nil || !ok {
		t.Fatalf("expected t1 feed lookup to remain active, got ok=%v err=%v", ok, err)
	}

	stats := store.Stats()
	if stats.ActiveEntries != 3 || stats.Evictions != 1 || stats.Hits < 3 {
		t.Fatalf("unexpected LRU stats: %+v", stats)
	}
}

func TestBoundedThreadStore_TTLExpiryAndPrune(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC))
	store, err := NewBoundedThreadStore(ThreadStoreConfig{
		MaxEntries: 2,
		TTL:        10 * time.Minute,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	r1, _, err := store.ResolveOrCreate("slack", "exp-1", "", "", nil)
	if err != nil {
		t.Fatalf("create exp-1 failed: %v", err)
	}
	clk.Advance(5 * time.Minute)
	r2, _, err := store.ResolveOrCreate("slack", "exp-2", "", "", nil)
	if err != nil {
		t.Fatalf("create exp-2 failed: %v", err)
	}

	// Advance 5m -> exp-1 is now at exactly TTL (expired), exp-2 still has 5m left.
	clk.Advance(5 * time.Minute)

	// LookupByFeedThread auto-evicts expired entry and returns ErrThreadExpired.
	if _, ok, err := store.LookupByFeedThread(r1.FeedThreadID, "slack"); ok || !errors.Is(err, ErrThreadExpired) {
		t.Fatalf("expected ErrThreadExpired for exp-1, got ok=%v err=%v", ok, err)
	}

	// Create exp-3, then expire both exp-2 and exp-3.
	if _, _, err := store.ResolveOrCreate("slack", "exp-3", "", "", nil); err != nil {
		t.Fatalf("create exp-3 failed: %v", err)
	}
	clk.Advance(15 * time.Minute)

	// LookupByExternal auto-evicts expired exp-2.
	if _, ok := store.LookupByExternal("slack", "exp-2"); ok {
		t.Fatalf("expected false for expired exp-2")
	}

	// ResolveOrCreate on expired exp-3 evicts old record and mints a fresh FeedThreadID.
	r3Fresh, created, err := store.ResolveOrCreate("slack", "exp-3", "", "", nil)
	if err != nil || !created {
		t.Fatalf("expected fresh creation after expiry, got created=%v err=%v", created, err)
	}
	if r3Fresh.FeedThreadID == r2.FeedThreadID {
		t.Fatalf("expected new FeedThreadID")
	}

	// Fill capacity with an expired tail and verify capacity check counts expiration instead of eviction.
	if _, _, err := store.ResolveOrCreate("slack", "exp-4", "", "", nil); err != nil {
		t.Fatalf("create exp-4 failed: %v", err)
	}
	clk.Advance(15 * time.Minute)
	if _, _, err := store.ResolveOrCreate("slack", "exp-5", "", "", nil); err != nil {
		t.Fatalf("create exp-5 failed: %v", err)
	}
	clk.Advance(15 * time.Minute)
	pruned := store.PruneExpired()
	if pruned != 2 {
		t.Fatalf("expected PruneExpired=2, got %d", pruned)
	}
	stats := store.Stats()
	if stats.ActiveEntries != 0 || stats.Expirations < 5 || stats.Evictions != 0 {
		t.Fatalf("unexpected expiry stats: %+v", stats)
	}
}

func TestBoundedThreadStore_AdversarialInputValidation(t *testing.T) {
	t.Parallel()

	store, err := NewBoundedThreadStore(ThreadStoreConfig{MaxEntries: 16, TTL: time.Hour})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	oversized := strings.Repeat("a", MaxThreadIDLength+1)

	cases := []struct {
		name       string
		channel    string
		extThread  string
		extChannel string
		sender     string
		wantErr    error
	}{
		{name: "blank channel", channel: "   ", extThread: "t1", wantErr: ErrBlankThreadIdentifier},
		{name: "blank external thread", channel: "slack", extThread: "", wantErr: ErrBlankThreadIdentifier},
		{name: "nul in channel", channel: "slack\x00evil", extThread: "t1", wantErr: ErrControlCharIdentifier},
		{name: "nul in external thread", channel: "slack", extThread: "t1\x00t2", wantErr: ErrControlCharIdentifier},
		{name: "newline in channel", channel: "slack\n", extThread: "t1", wantErr: ErrControlCharIdentifier},
		{name: "del char in external thread", channel: "slack", extThread: "t1\x7f", wantErr: ErrControlCharIdentifier},
		{name: "ctrl in optional extChannel", channel: "slack", extThread: "t1", extChannel: "C\r1", wantErr: ErrControlCharIdentifier},
		{name: "ctrl in optional sender", channel: "slack", extThread: "t1", sender: "U\t1", wantErr: ErrControlCharIdentifier},
		{name: "oversized channel", channel: oversized, extThread: "t1", wantErr: ErrOversizedThreadIdentifier},
		{name: "oversized external thread", channel: "slack", extThread: oversized, wantErr: ErrOversizedThreadIdentifier},
		{name: "oversized extChannel", channel: "slack", extThread: "t1", extChannel: oversized, wantErr: ErrOversizedThreadIdentifier},
		{name: "oversized sender", channel: "slack", extThread: "t1", sender: oversized, wantErr: ErrOversizedThreadIdentifier},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, _, err := store.ResolveOrCreate(tc.channel, tc.extThread, tc.extChannel, tc.sender, nil); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ResolveOrCreate(%s): expected %v, got %v", tc.name, tc.wantErr, err)
			}
		})
	}

	// LookupByFeedThread rejects blank/oversized/control IDs.
	if _, _, err := store.LookupByFeedThread("", "slack"); !errors.Is(err, ErrBlankThreadIdentifier) {
		t.Fatalf("expected ErrBlankThreadIdentifier for blank feedThreadID, got %v", err)
	}
	if _, _, err := store.LookupByFeedThread("thr-1", ""); !errors.Is(err, ErrBlankThreadIdentifier) {
		t.Fatalf("expected ErrBlankThreadIdentifier for blank expectedChannel, got %v", err)
	}
	if _, _, err := store.LookupByFeedThread(oversized, "slack"); !errors.Is(err, ErrOversizedThreadIdentifier) {
		t.Fatalf("expected ErrOversizedThreadIdentifier, got %v", err)
	}
	if _, _, err := store.LookupByFeedThread("thr-1\x00", "slack"); !errors.Is(err, ErrControlCharIdentifier) {
		t.Fatalf("expected ErrControlCharIdentifier, got %v", err)
	}

	// LookupByExternal fails closed on invalid inputs.
	if _, ok := store.LookupByExternal("", "t1"); ok {
		t.Fatalf("expected false for blank channel")
	}
	if _, ok := store.LookupByExternal("slack", oversized); ok {
		t.Fatalf("expected false for oversized externalThreadID")
	}
}

func TestSMSCorrelationToken_FormatAndParse(t *testing.T) {
	t.Parallel()

	// Round-trip with generated FeedThreadID.
	store, err := NewBoundedThreadStore(ThreadStoreConfig{MaxEntries: 4, TTL: time.Hour})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}
	rec, _, err := store.ResolveOrCreate("sms", "+15551234567", "", "+15551234567", nil)
	if err != nil {
		t.Fatalf("ResolveOrCreate failed: %v", err)
	}
	tok := FormatSMSCorrelationToken(rec.FeedThreadID)
	wantTok := "[#t:" + rec.FeedThreadID + "]"
	if tok != wantTok {
		t.Fatalf("expected %q, got %q", wantTok, tok)
	}

	parsed, ok := ParseSMSCorrelationToken("Ack! Deploying now " + tok + " thanks")
	if !ok || parsed != rec.FeedThreadID {
		t.Fatalf("expected parsed %q (ok=true), got %q (ok=%v)", rec.FeedThreadID, parsed, ok)
	}

	// Skips malformed prefix and extracts valid token later in message.
	parsedSkip, ok := ParseSMSCorrelationToken("ignore [#t:bad!char] and use [#t:ABC_123-xyz]")
	if !ok || parsedSkip != "ABC_123-xyz" {
		t.Fatalf("expected ABC_123-xyz, got %q (ok=%v)", parsedSkip, ok)
	}

	// Invalid / adversarial cases fail closed.
	invalidFormats := []string{
		"",
		"   ",
		"has space",
		"bad!char",
		"bad\x00nul",
		strings.Repeat("x", MaxSMSCorrelationTokenIDLen+1),
	}
	for _, bad := range invalidFormats {
		if got := FormatSMSCorrelationToken(bad); got != "" {
			t.Fatalf("expected empty token for invalid input %q, got %q", bad, got)
		}
	}

	invalidBodies := []string{
		"",
		"no token here",
		"unclosed [#t:abc123",
		"empty [#t:]",
		"bad charset [#t:abc$123]",
		"oversized [#t:" + strings.Repeat("a", MaxSMSCorrelationTokenIDLen+1) + "]",
	}
	for _, body := range invalidBodies {
		if got, ok := ParseSMSCorrelationToken(body); ok || got != "" {
			t.Fatalf("expected failure for body %q, got %q (ok=%v)", body, got, ok)
		}
	}
}

func TestBoundedThreadStore_ConcurrentRaceHammer(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC))
	store, err := NewBoundedThreadStore(ThreadStoreConfig{
		MaxEntries: 32,
		TTL:        time.Minute,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewBoundedThreadStore failed: %v", err)
	}

	channels := []string{"slack", "discord", "teams", "sms"}
	const workers = 16
	const iterations = 50

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		workerID := w
		goroutinelabels.NewGoroutine("thread_store_race_worker", "concurrent thread store race hammer").
			WithWaitGroup(&wg).
			StartSimple(func() {
				ch := channels[workerID%len(channels)]
				otherCh := channels[(workerID+1)%len(channels)]
				for i := 0; i < iterations; i++ {
					extID := fmt.Sprintf("thread-%d-%d", workerID%4, i%10)
					rec, _, err := store.ResolveOrCreate(ch, extID, "C1", "U1", map[string]string{"iter": fmt.Sprintf("%d", i)})
					if err != nil {
						t.Errorf("worker %d ResolveOrCreate failed: %v", workerID, err)
						return
					}
					_, _ = store.LookupByExternal(ch, extID)
					if _, _, lookupErr := store.LookupByFeedThread(rec.FeedThreadID, otherCh); lookupErr != nil && !errors.Is(lookupErr, ErrCrossChannelMismatch) && !errors.Is(lookupErr, ErrThreadExpired) {
						t.Errorf("worker %d unexpected cross-channel error: %v", workerID, lookupErr)
						return
					}
					if i%15 == 0 {
						_ = store.PruneExpired()
						_ = store.Stats()
					}
				}
			})
	}
	wg.Wait()

	stats := store.Stats()
	if stats.ActiveEntries > stats.MaxEntries {
		t.Fatalf("ActiveEntries %d exceeded MaxEntries %d", stats.ActiveEntries, stats.MaxEntries)
	}
}
