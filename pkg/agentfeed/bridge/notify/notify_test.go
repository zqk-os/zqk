package notify

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubDispatcher struct {
	mu      sync.Mutex
	sent    []bridge.EgressMessage
	failCh  map[bridge.Channel]error
	failAll error
}

func (s *stubDispatcher) Dispatch(_ context.Context, msg bridge.EgressMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failAll != nil {
		return s.failAll
	}
	if err, ok := s.failCh[msg.Channel]; ok && err != nil {
		return err
	}
	s.sent = append(s.sent, msg)
	return nil
}

func (s *stubDispatcher) messages() []bridge.EgressMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]bridge.EgressMessage, len(s.sent))
	copy(out, s.sent)
	return out
}

type stubEgressAdapter struct {
	ch   bridge.Channel
	sent []bridge.EgressMessage
}

func (a *stubEgressAdapter) Channel() bridge.Channel { return a.ch }
func (a *stubEgressAdapter) Send(_ context.Context, msg bridge.EgressMessage) error {
	a.sent = append(a.sent, msg)
	return nil
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{now: t.UTC()}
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

func TestSeverityValidationAndOrdering(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw     string
		want    Severity
		wantErr bool
	}{
		{raw: "info", want: SeverityInfo},
		{raw: "  WARNING ", want: SeverityWarning},
		{raw: "Critical", want: SeverityCritical},
		{raw: "", wantErr: true},
		{raw: "urgent", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ParseSeverity(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseSeverity(%q): expected error, got %q", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseSeverity(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParseSeverity(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	if !SeverityCritical.AtLeast(SeverityWarning) || !SeverityWarning.AtLeast(SeverityInfo) {
		t.Fatalf("expected critical >= warning >= info")
	}
	if SeverityInfo.AtLeast(SeverityWarning) {
		t.Fatalf("expected info < warning")
	}
	if Severity("unknown").AtLeast(SeverityInfo) {
		t.Fatalf("expected invalid severity to return false")
	}
}

func TestQuietHoursValidationAndEvaluation(t *testing.T) {
	t.Parallel()

	invalidCases := []struct {
		name string
		qh   *QuietHours
	}{
		{name: "negative start", qh: &QuietHours{Enabled: true, StartHour: -1, EndHour: 7}},
		{name: "start > 23", qh: &QuietHours{Enabled: true, StartHour: 24, EndHour: 7}},
		{name: "negative end", qh: &QuietHours{Enabled: true, StartHour: 22, EndHour: -1}},
		{name: "end > 23", qh: &QuietHours{Enabled: true, StartHour: 22, EndHour: 24}},
		{name: "equal hours enabled", qh: &QuietHours{Enabled: true, StartHour: 8, EndHour: 8}},
		{name: "bad timezone", qh: &QuietHours{Enabled: true, StartHour: 22, EndHour: 7, Timezone: "Mars/Olympus"}},
	}
	for _, tc := range invalidCases {
		if err := tc.qh.Validate(); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
		if _, err := tc.qh.IsQuiet(time.Now()); err == nil {
			t.Fatalf("%s: expected IsQuiet error", tc.name)
		}
	}

	// Nil and disabled quiet hours are never quiet.
	var nilQH *QuietHours
	if quiet, err := nilQH.IsQuiet(time.Now()); err != nil || quiet {
		t.Fatalf("nil quiet hours: got (%v, %v), want (false, nil)", quiet, err)
	}
	disabled := &QuietHours{Enabled: false, StartHour: 22, EndHour: 7}
	if quiet, err := disabled.IsQuiet(time.Date(2026, 6, 1, 23, 0, 0, 0, time.UTC)); err != nil || quiet {
		t.Fatalf("disabled quiet hours: got (%v, %v), want (false, nil)", quiet, err)
	}

	// Wrap-around window 22:00 - 07:00 UTC.
	wrap := &QuietHours{Enabled: true, StartHour: 22, EndHour: 7, Timezone: ""}
	evalCases := []struct {
		hour int
		want bool
	}{
		{hour: 21, want: false},
		{hour: 22, want: true},
		{hour: 23, want: true},
		{hour: 0, want: true},
		{hour: 6, want: true},
		{hour: 7, want: false},
		{hour: 12, want: false},
	}
	for _, tc := range evalCases {
		ts := time.Date(2026, 6, 1, tc.hour, 30, 0, 0, time.UTC)
		got, err := wrap.IsQuiet(ts)
		if err != nil {
			t.Fatalf("wrap hour=%d unexpected error: %v", tc.hour, err)
		}
		if got != tc.want {
			t.Fatalf("wrap hour=%d got %v, want %v", tc.hour, got, tc.want)
		}
	}

	// Standard daytime window 09:00 - 17:00 in America/New_York (EDT = UTC-4 in June).
	day := &QuietHours{Enabled: true, StartHour: 9, EndHour: 17, Timezone: "America/New_York"}
	// 14:00 UTC == 10:00 EDT (quiet)
	if quiet, err := day.IsQuiet(time.Date(2026, 6, 1, 14, 0, 0, 0, time.UTC)); err != nil || !quiet {
		t.Fatalf("daytime quiet check: got (%v, %v), want (true, nil)", quiet, err)
	}
	// 22:00 UTC == 18:00 EDT (not quiet)
	if quiet, err := day.IsQuiet(time.Date(2026, 6, 1, 22, 0, 0, 0, time.UTC)); err != nil || quiet {
		t.Fatalf("daytime non-quiet check: got (%v, %v), want (false, nil)", quiet, err)
	}
}

func TestRuleSetValidationFailClosed(t *testing.T) {
	t.Parallel()

	var nilSet *RuleSet
	if err := nilSet.Validate(); err == nil {
		t.Fatalf("expected error for nil RuleSet")
	}

	validRule := AlertRule{
		ID:          "r1",
		Enabled:     true,
		EventKinds:  []EventKind{EventKindPRMerged},
		MinSeverity: SeverityInfo,
		Channels:    []bridge.Channel{bridge.ChannelSlack},
	}

	cases := []struct {
		name string
		rs   *RuleSet
	}{
		{name: "missing rule id", rs: &RuleSet{Rules: []AlertRule{{EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}}}}},
		{name: "empty event kinds", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}}}}},
		{name: "invalid event kind", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{"bogus"}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}}}}},
		{name: "invalid min severity", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: "bogus", Channels: []bridge.Channel{bridge.ChannelSlack}}}}},
		{name: "empty channels", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo}}}},
		{name: "blank channel", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{"   "}}}}},
		{name: "duplicate channel", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{"slack", "SLACK"}}}}},
		{name: "negative cooldown", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}, Cooldown: -time.Second}}}},
		{name: "negative rate limit", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}, RateLimitPerHour: -1}}}},
		{name: "invalid quiet hours", rs: &RuleSet{Rules: []AlertRule{{ID: "r1", EventKinds: []EventKind{EventKindPRMerged}, MinSeverity: SeverityInfo, Channels: []bridge.Channel{bridge.ChannelSlack}, QuietHours: &QuietHours{Enabled: true, StartHour: 25, EndHour: 6}}}}},
		{name: "duplicate rule ids", rs: &RuleSet{Rules: []AlertRule{validRule, validRule}}},
	}

	for _, tc := range cases {
		if err := tc.rs.Validate(); err == nil {
			t.Fatalf("%s: expected validation failure", tc.name)
		}
	}
}

func TestSaveAndLoadRuleSet_JSONAndYAML(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	rs := &RuleSet{
		Version:       1,
		DigestEnabled: true,
		Rules: []AlertRule{
			{
				ID:               "ops-critical",
				Name:             "Ops Critical",
				Enabled:          true,
				EventKinds:       []EventKind{EventKindGateBlocked, EventKindDaemonUnhealthy},
				MinSeverity:      SeverityWarning,
				Channels:         []bridge.Channel{bridge.ChannelSlack, bridge.ChannelTelegram},
				Recipients:       map[bridge.Channel]string{bridge.ChannelSlack: "#ops"},
				Cooldown:         5 * time.Minute,
				RateLimitPerHour: 10,
				QuietHours: &QuietHours{
					Enabled:        true,
					StartHour:      22,
					EndHour:        7,
					Timezone:       "UTC",
					BypassCritical: true,
				},
			},
		},
	}

	for _, name := range []string{"rules.json", "rules.yaml"} {
		path := filepath.Join(tmpDir, name)
		if err := SaveRuleSet(path, rs); err != nil {
			t.Fatalf("SaveRuleSet(%s): %v", name, err)
		}
		loaded, err := LoadRuleSet(path)
		if err != nil {
			t.Fatalf("LoadRuleSet(%s): %v", name, err)
		}
		if len(loaded.Rules) != 1 || loaded.Rules[0].ID != "ops-critical" || !loaded.DigestEnabled {
			t.Fatalf("LoadRuleSet(%s) mismatch: %+v", name, loaded)
		}
	}

	// Negative boundaries: empty paths, missing file, corrupt JSON/YAML, invalid ruleset.
	if err := SaveRuleSet("", rs); err == nil {
		t.Fatalf("expected error on empty save path")
	}
	if _, err := LoadRuleSet(""); err == nil {
		t.Fatalf("expected error on empty load path")
	}
	if _, err := LoadRuleSet(filepath.Join(tmpDir, "missing.json")); err == nil {
		t.Fatalf("expected error on missing file")
	}
	badJSON := filepath.Join(tmpDir, "bad.json")
	if err := fileutil.WriteDurableSecureFile(badJSON, []byte("{not-json")); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := LoadRuleSet(badJSON); err == nil {
		t.Fatalf("expected error on corrupt json")
	}
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteDurableSecureFile(badYAML, []byte("rules: [:::")); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := LoadRuleSet(badYAML); err == nil {
		t.Fatalf("expected error on corrupt yaml")
	}
	invalidFile := filepath.Join(tmpDir, "invalid.json")
	if err := fileutil.WriteDurableSecureFile(invalidFile, []byte(`{"rules":[{"id":"r1","channels":[]}]}`)); err != nil {
		t.Fatalf("write invalid ruleset: %v", err)
	}
	if _, err := LoadRuleSet(invalidFile); err == nil {
		t.Fatalf("expected validation error on invalid ruleset file")
	}
}

func TestAlertRouter_MatchingQuietHoursDedupRateLimitAndDigest(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 6, 1, 23, 0, 0, 0, time.UTC)) // 23:00 UTC (inside 22..07 quiet window)
	disp := &stubDispatcher{}

	rs := &RuleSet{
		Version:       1,
		DigestEnabled: true,
		Rules: []AlertRule{
			{
				ID:               "all-alerts",
				Enabled:          true,
				EventKinds:       []EventKind{EventKindWildcard},
				MinSeverity:      SeverityInfo,
				Channels:         []bridge.Channel{bridge.ChannelSlack},
				Recipients:       map[bridge.Channel]string{"SLACK": "#alerts"},
				Cooldown:         10 * time.Minute,
				RateLimitPerHour: 2,
				QuietHours: &QuietHours{
					Enabled:        true,
					StartHour:      22,
					EndHour:        7,
					Timezone:       "UTC",
					BypassCritical: true,
				},
			},
			{
				ID:          "disabled-rule",
				Enabled:     false,
				EventKinds:  []EventKind{EventKindWildcard},
				MinSeverity: SeverityInfo,
				Channels:    []bridge.Channel{bridge.ChannelTelegram},
			},
		},
	}

	router, err := NewAlertRouter(AlertRouterConfig{
		Rules:      rs,
		Dispatcher: disp,
		Clock:      clk.Now,
	})
	if err != nil {
		t.Fatalf("NewAlertRouter: %v", err)
	}

	// 1. Non-critical during quiet hours -> suppressed & queued to digest.
	r1 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-1",
		Kind:     EventKindPRMerged,
		Severity: SeverityInfo,
		Title:    "PR #42 merged",
		Body:     "Clean merge into main",
	})
	if r1.MatchedRules != 1 || r1.SuppressedQuietHours != 1 || r1.Sent != 0 {
		t.Fatalf("expected quiet hours suppression, got %+v", r1)
	}
	if router.DigestBuffer().Len() != 1 {
		t.Fatalf("expected 1 event in digest buffer, got %d", router.DigestBuffer().Len())
	}

	// 2. Critical during quiet hours -> bypasses quiet hours and sends.
	r2 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-2",
		Kind:     EventKindDaemonUnhealthy,
		Severity: SeverityCritical,
		Title:    "Daemon unreachable",
		DedupKey: "daemon-down",
		Metadata: map[string]string{"host": "node-1"},
	})
	if r2.Sent != 1 || r2.SuppressedQuietHours != 0 {
		t.Fatalf("expected critical bypass send, got %+v", r2)
	}
	msgs := disp.messages()
	if len(msgs) != 1 || msgs[0].Recipient != "#alerts" || msgs[0].Metadata["rule_id"] != "all-alerts" {
		t.Fatalf("unexpected dispatched message: %+v", msgs)
	}

	// 3. Burst duplicate within cooldown -> suppressed by dedup.
	r3 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-3",
		Kind:     EventKindDaemonUnhealthy,
		Severity: SeverityCritical,
		Title:    "Daemon unreachable",
		DedupKey: "daemon-down",
	})
	if r3.SuppressedDedup != 1 || r3.Sent != 0 {
		t.Fatalf("expected dedup suppression, got %+v", r3)
	}

	// 4. Advance past cooldown (11m), different event sends (hits 2/hour rate limit).
	clk.Advance(11 * time.Minute)
	r4 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-4",
		Kind:     EventKindDaemonUnhealthy,
		Severity: SeverityCritical,
		Title:    "Daemon still unreachable",
		DedupKey: "daemon-down",
	})
	if r4.Sent != 1 {
		t.Fatalf("expected send after cooldown expiry, got %+v", r4)
	}

	// 5. Third distinct event within the same hour -> suppressed by rate limit.
	r5 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-5",
		Kind:     EventKindGateBlocked,
		Severity: SeverityCritical,
		Title:    "Release gate blocked",
		DedupKey: "gate-99",
	})
	if r5.SuppressedRateLimit != 1 || r5.Sent != 0 {
		t.Fatalf("expected rate limit suppression, got %+v", r5)
	}

	// 6. Advance 9 hours (08:11 UTC, outside quiet hours & outside 1h rate window) -> sends!
	clk.Advance(9 * time.Hour)
	r6 := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-6",
		Kind:     EventKindReleaseComplete,
		Severity: SeverityInfo,
		Title:    "v0.23.0 released",
	})
	if r6.Sent != 1 {
		t.Fatalf("expected send after quiet hours & rate window reset, got %+v", r6)
	}

	// 7. Flush digest -> dispatches 1 buffered event and clears buffer.
	flushed, err := router.FlushDigest(context.Background(), bridge.ChannelSlack, "#digest")
	if err != nil || flushed != 1 {
		t.Fatalf("FlushDigest: got (%d, %v), want (1, nil)", flushed, err)
	}
	if router.DigestBuffer().Len() != 0 {
		t.Fatalf("expected empty digest buffer after flush")
	}
	// Second flush on empty buffer is a no-op.
	flushed2, err := router.FlushDigest(context.Background(), bridge.ChannelSlack, "#digest")
	if err != nil || flushed2 != 0 {
		t.Fatalf("empty FlushDigest: got (%d, %v), want (0, nil)", flushed2, err)
	}
}

func TestAlertRouter_FailingTransportAndBounds(t *testing.T) {
	t.Parallel()

	// Nil dispatcher fails closed.
	if _, err := NewAlertRouter(AlertRouterConfig{}); err == nil {
		t.Fatalf("expected error on nil dispatcher")
	}
	// Invalid rules fail closed.
	if _, err := NewAlertRouter(AlertRouterConfig{
		Dispatcher: &stubDispatcher{},
		Rules:      &RuleSet{Rules: []AlertRule{{ID: "bad"}}},
	}); err == nil {
		t.Fatalf("expected error on invalid rules")
	}

	clk := newFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	disp := &stubDispatcher{
		failCh: map[bridge.Channel]error{
			bridge.ChannelTelegram: errors.New("telegram timeout"),
		},
	}
	router, err := NewAlertRouter(AlertRouterConfig{
		Dispatcher:      disp,
		Clock:           clk.Now,
		MaxDedupEntries: 2,
		DigestBuffer:    NewDigestBuffer(2),
		Rules: &RuleSet{
			Rules: []AlertRule{
				{
					ID:          "multi-ch",
					Enabled:     true,
					EventKinds:  []EventKind{EventKindGateBlocked},
					MinSeverity: SeverityWarning,
					Channels:    []bridge.Channel{bridge.ChannelSlack, bridge.ChannelTelegram},
					Cooldown:    time.Hour,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAlertRouter: %v", err)
	}

	// Partial transport failure: slack succeeds, telegram fails closed.
	rep := router.Evaluate(context.Background(), AlertEvent{
		ID:       "ev-fail",
		Kind:     EventKindGateBlocked,
		Severity: SeverityWarning,
		Title:    "Gate blocked",
	})
	if rep.Sent != 1 || rep.Failed != 1 {
		t.Fatalf("expected 1 sent and 1 failed, got %+v", rep)
	}

	// Trigger dedup cache eviction with MaxDedupEntries=2.
	for i := 0; i < 4; i++ {
		clk.Advance(time.Second)
		router.Evaluate(context.Background(), AlertEvent{
			Kind:     EventKindGateBlocked,
			Severity: SeverityWarning,
			Title:    "Gate blocked",
			DedupKey: strings.Repeat("k", i+1),
		})
	}

	// Digest buffer ring eviction (capacity=2, add 3 -> 1 dropped).
	buf := router.DigestBuffer()
	buf.Add(AlertEvent{Kind: EventKindPRMerged, Severity: SeverityInfo, Title: "one", Body: strings.Repeat("x", 200)})
	buf.Add(AlertEvent{Kind: EventKindPRMerged, Severity: SeverityWarning, Title: "two"})
	buf.Add(AlertEvent{Kind: EventKindPRMerged, Severity: SeverityCritical, Title: "three"})
	if buf.Len() != 2 || buf.Dropped() != 1 {
		t.Fatalf("ring buffer: len=%d dropped=%d, want len=2 dropped=1", buf.Len(), buf.Dropped())
	}

	// FlushDigest failure preserves buffered events!
	if _, err := router.FlushDigest(context.Background(), "", "#ops"); err == nil {
		t.Fatalf("expected error on empty channel flush")
	}
	if n, err := router.FlushDigest(context.Background(), bridge.ChannelTelegram, "@ops"); err == nil || n != 0 {
		t.Fatalf("expected flush failure on failing channel, got (%d, %v)", n, err)
	}
	if buf.Len() != 2 {
		t.Fatalf("expected digest buffer preserved after failed flush, len=%d", buf.Len())
	}

	// UpdateRules fail-closed on invalid rules, succeeds on valid rules.
	if err := router.UpdateRules(&RuleSet{Rules: []AlertRule{{ID: "bad"}}}); err == nil {
		t.Fatalf("expected UpdateRules error on invalid rules")
	}
	if err := router.UpdateRules(&RuleSet{
		DigestEnabled: true,
		Rules: []AlertRule{
			{
				ID:          "updated",
				Enabled:     true,
				EventKinds:  []EventKind{EventKindApprovalRequired},
				MinSeverity: SeverityInfo,
				Channels:    []bridge.Channel{bridge.ChannelSlack},
			},
		},
	}); err != nil {
		t.Fatalf("UpdateRules valid failed: %v", err)
	}
}

func TestEgressRouterDispatcherIntegration(t *testing.T) {
	t.Parallel()

	// Nil router fails closed.
	nilDisp := NewEgressRouterDispatcher(nil)
	if err := nilDisp.Dispatch(context.Background(), bridge.EgressMessage{Channel: bridge.ChannelSlack}); err == nil {
		t.Fatalf("expected error for nil egress router")
	}

	reg := bridge.NewEgressRegistry()
	adapter := &stubEgressAdapter{ch: bridge.ChannelSlack}
	if err := reg.Register(adapter); err != nil {
		t.Fatalf("register adapter: %v", err)
	}
	egressRouter := bridge.NewEgressRouter(bridge.EgressRouterConfig{
		Registry:       reg,
		DisableRetries: true,
	})

	router, err := NewAlertRouter(AlertRouterConfig{
		Dispatcher: NewEgressRouterDispatcher(egressRouter),
		Rules: &RuleSet{
			Rules: []AlertRule{
				{
					ID:          "to-slack",
					Enabled:     true,
					EventKinds:  []EventKind{EventKindReleaseComplete},
					MinSeverity: SeverityInfo,
					Channels:    []bridge.Channel{bridge.ChannelSlack},
					Recipients:  map[bridge.Channel]string{bridge.ChannelSlack: "#releases"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAlertRouter: %v", err)
	}

	rep := router.Evaluate(context.Background(), AlertEvent{
		ID:       "rel-1",
		Kind:     EventKindReleaseComplete,
		Severity: SeverityInfo,
		Title:    "Release complete",
	})
	if rep.Sent != 1 || len(adapter.sent) != 1 {
		t.Fatalf("expected 1 delivered message via EgressRouter, rep=%+v sent=%d", rep, len(adapter.sent))
	}
}

func TestAlertRouter_ConcurrencyRaceSafety(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	disp := &stubDispatcher{}
	router, err := NewAlertRouter(AlertRouterConfig{
		Dispatcher: disp,
		Clock:      clk.Now,
		Rules: &RuleSet{
			DigestEnabled: true,
			Rules: []AlertRule{
				{
					ID:               "burst",
					Enabled:          true,
					EventKinds:       []EventKind{EventKindGateBlocked},
					MinSeverity:      SeverityInfo,
					Channels:         []bridge.Channel{bridge.ChannelSlack},
					Cooldown:         time.Minute,
					RateLimitPerHour: 5,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAlertRouter: %v", err)
	}

	const workers = 32
	var wg sync.WaitGroup
	var sentTotal atomic.Int64
	var dedupTotal atomic.Int64

	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("notify_test_burst", "concurrent alert evaluation race test").
			WithWaitGroup(&wg).
			StartSimple(func() {
				rep := router.Evaluate(context.Background(), AlertEvent{
					Kind:     EventKindGateBlocked,
					Severity: SeverityWarning,
					Title:    "Concurrent burst",
					DedupKey: "same-key",
				})
				sentTotal.Add(int64(rep.Sent))
				dedupTotal.Add(int64(rep.SuppressedDedup))
			})
	}
	wg.Wait()

	if sentTotal.Load() != 1 || dedupTotal.Load() != workers-1 {
		t.Fatalf("expected exactly 1 sent and %d deduped under concurrency, got sent=%d dedup=%d",
			workers-1, sentTotal.Load(), dedupTotal.Load())
	}
}

func TestAlertRouter_ConcurrentEvaluateAndFlushDigest(t *testing.T) {
	t.Parallel()

	clk := newFakeClock(time.Date(2026, 6, 1, 23, 30, 0, 0, time.UTC))
	disp := &stubDispatcher{}
	router, err := NewAlertRouter(AlertRouterConfig{
		Dispatcher: disp,
		Clock:      clk.Now,
		Rules: &RuleSet{
			DigestEnabled: true,
			Rules: []AlertRule{
				{
					ID:          "quiet-digest",
					Enabled:     true,
					EventKinds:  []EventKind{EventKindPRMerged},
					MinSeverity: SeverityInfo,
					Channels:    []bridge.Channel{bridge.ChannelSlack},
					QuietHours: &QuietHours{
						Enabled:        true,
						StartHour:      22,
						EndHour:        7,
						Timezone:       "UTC",
						BypassCritical: true,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAlertRouter: %v", err)
	}

	const workers = 16
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		goroutinelabels.NewGoroutine("notify_test_eval", "concurrent quiet hours alert eval").
			WithWaitGroup(&wg).
			StartSimple(func() {
				router.Evaluate(context.Background(), AlertEvent{
					Kind:     EventKindPRMerged,
					Severity: SeverityInfo,
					Title:    "PR merged during quiet hours",
					Body:     strings.Repeat("detail ", 30),
					Metadata: map[string]string{"repo": "zqk"},
				})
			})
		goroutinelabels.NewGoroutine("notify_test_flush", "concurrent digest flush").
			WithWaitGroup(&wg).
			StartSimple(func() {
				_, _ = router.FlushDigest(context.Background(), bridge.ChannelSlack, "#digest")
			})
	}
	wg.Wait()

	// Final flush drains any remaining buffered events cleanly.
	if _, err := router.FlushDigest(context.Background(), bridge.ChannelSlack, "#digest"); err != nil {
		t.Fatalf("final FlushDigest failed: %v", err)
	}
	if router.DigestBuffer().Len() != 0 {
		t.Fatalf("expected empty digest buffer after final flush, got %d", router.DigestBuffer().Len())
	}
}

func TestDigestBuffer_NilDefaultAndTruncationBoundaries(t *testing.T) {
	t.Parallel()

	// Nil receiver safety.
	var nilBuf *DigestBuffer
	nilBuf.Add(AlertEvent{Title: "ignored"})
	if nilBuf.Len() != 0 || nilBuf.Dropped() != 0 {
		t.Fatalf("expected zero len/dropped on nil buffer")
	}
	if evs, dropped := nilBuf.Snapshot(); evs != nil || dropped != 0 {
		t.Fatalf("expected nil snapshot on nil buffer")
	}
	nilBuf.Clear()

	// Default capacity when maxEvents <= 0.
	defBuf := NewDigestBuffer(0)
	if defBuf.maxEvents != DefaultDigestMaxEvents {
		t.Fatalf("expected default capacity %d, got %d", DefaultDigestMaxEvents, defBuf.maxEvents)
	}
	ev := AlertEvent{
		Kind:     EventKindPRMerged,
		Severity: SeverityInfo,
		Title:    "Long body test",
		Body:     strings.Repeat("a", maxDigestBodySnippetLen+50),
		Metadata: map[string]string{"k": "v"},
	}
	defBuf.Add(ev)
	ev.Metadata["k"] = "mutated"
	snap, dropped := defBuf.Snapshot()
	if len(snap) != 1 || dropped != 0 || snap[0].Metadata["k"] != "v" {
		t.Fatalf("expected defensive metadata clone in DigestBuffer, got %+v", snap)
	}

	msg := FormatDigestMessage(bridge.ChannelSlack, "#ops", time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC), snap, 2)
	if !strings.Contains(msg.Summary, "[+2 dropped]") {
		t.Fatalf("expected dropped suffix in digest summary, got %q", msg.Summary)
	}
	if !strings.Contains(msg.Body, digestTruncateSuffix) {
		t.Fatalf("expected truncated body snippet in digest message, got %q", msg.Body)
	}
	if got := truncateSnippet("abcdef", 2); got != digestTruncateSuffix {
		t.Fatalf("expected suffix when maxLen <= len(suffix), got %q", got)
	}
}

func TestAlertRuleMatchingAndRouterEdgeCases(t *testing.T) {
	t.Parallel()

	rule := AlertRule{
		ID:          "warn-only",
		Enabled:     true,
		EventKinds:  []EventKind{EventKindGateBlocked},
		MinSeverity: SeverityWarning,
		Channels:    []bridge.Channel{bridge.ChannelSlack},
	}
	if rule.Matches(AlertEvent{Kind: EventKindGateBlocked, Severity: SeverityInfo}) {
		t.Fatalf("expected below-min-severity event not to match")
	}
	if rule.Matches(AlertEvent{Kind: EventKindWildcard, Severity: SeverityCritical}) {
		t.Fatalf("expected wildcard event kind on event not to match")
	}
	if rule.Matches(AlertEvent{Kind: EventKind("unknown"), Severity: SeverityCritical}) {
		t.Fatalf("expected invalid event kind not to match")
	}
	if rule.Matches(AlertEvent{Kind: EventKindPRMerged, Severity: SeverityCritical}) {
		t.Fatalf("expected non-matching event kind not to match")
	}
	if got := rule.RecipientFor(bridge.ChannelSlack); got != "" {
		t.Fatalf("expected empty recipient when map is nil, got %q", got)
	}

	// SaveRuleSet fail-closed on invalid ruleset.
	if err := SaveRuleSet(filepath.Join(t.TempDir(), "bad.json"), &RuleSet{Rules: []AlertRule{{ID: "bad"}}}); err == nil {
		t.Fatalf("expected SaveRuleSet error on invalid ruleset")
	}

	// Router with nil Rules and disabled digest: FlushDigest is a clean no-op, nil ctx handled.
	disp := &stubDispatcher{}
	router, err := NewAlertRouter(AlertRouterConfig{Dispatcher: disp})
	if err != nil {
		t.Fatalf("NewAlertRouter with nil rules: %v", err)
	}
	var nilCtx context.Context
	rep := router.Evaluate(nilCtx, AlertEvent{Kind: EventKindPRMerged, Severity: SeverityInfo, Title: "no rules"})
	if rep.MatchedRules != 0 || rep.Sent != 0 {
		t.Fatalf("expected 0 matches on empty ruleset, got %+v", rep)
	}
	if n, err := router.FlushDigest(nilCtx, bridge.ChannelSlack, "#ops"); err != nil || n != 0 {
		t.Fatalf("expected (0, nil) when digest disabled, got (%d, %v)", n, err)
	}
}
