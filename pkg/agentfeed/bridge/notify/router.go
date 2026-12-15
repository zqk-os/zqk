package notify

import (
	"context"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// DefaultMaxDedupEntries bounds the in-memory deduplication cache size.
	DefaultMaxDedupEntries = 4096

	rateLimitWindow = time.Hour
	keySeparator    = "|"

	errMsgNilEgressRouter         = "notify dispatcher: nil egress router"
	errMsgNilDispatcher           = "notify: alert router requires non-nil dispatcher"
	errFmtRouterInvalidRules      = "notify: alert router invalid rules: %w"
	errFmtUpdateRules             = "notify: update rules: %w"
	errMsgFlushDigestEmptyChannel = "notify: flush digest: empty channel"
	errFmtFlushDigestDispatch     = "notify: flush digest to %q: %w"
)

// Dispatcher is the vendor-neutral outbound delivery contract used by AlertRouter.
type Dispatcher interface {
	Dispatch(ctx context.Context, msg bridge.EgressMessage) error
}

type egressRouterDispatcher struct {
	router *bridge.EgressRouter
}

// NewEgressRouterDispatcher adapts a bridge.EgressRouter to the notify.Dispatcher interface.
func NewEgressRouterDispatcher(r *bridge.EgressRouter) Dispatcher {
	return &egressRouterDispatcher{router: r}
}

func (d *egressRouterDispatcher) Dispatch(ctx context.Context, msg bridge.EgressMessage) error {
	if d == nil || d.router == nil {
		return errfmt.Errorf(errMsgNilEgressRouter)
	}
	return d.router.Dispatch(ctx, msg)
}

// OutcomeStatus records the disposition of a single (rule, channel) evaluation.
type OutcomeStatus string

const (
	OutcomeSent                 OutcomeStatus = "sent"
	OutcomeSuppressedQuietHours OutcomeStatus = "suppressed_quiet_hours"
	OutcomeSuppressedDedup      OutcomeStatus = "suppressed_dedup"
	OutcomeSuppressedRateLimit  OutcomeStatus = "suppressed_rate_limit"
	OutcomeFailed               OutcomeStatus = "failed"
)

// ChannelOutcome captures the result of routing an alert to one channel for one rule.
type ChannelOutcome struct {
	RuleID    string         `json:"rule_id"`
	Channel   bridge.Channel `json:"channel"`
	Recipient string         `json:"recipient,omitempty"`
	Status    OutcomeStatus  `json:"status"`
	Error     string         `json:"error,omitempty"`
}

// DispatchReport summarizes the evaluation and delivery results for a single AlertEvent.
type DispatchReport struct {
	EventID              string           `json:"event_id,omitempty"`
	MatchedRules         int              `json:"matched_rules"`
	Sent                 int              `json:"sent"`
	SuppressedQuietHours int              `json:"suppressed_quiet_hours"`
	SuppressedDedup      int              `json:"suppressed_dedup"`
	SuppressedRateLimit  int              `json:"suppressed_rate_limit"`
	Failed               int              `json:"failed"`
	Outcomes             []ChannelOutcome `json:"outcomes,omitempty"`
}

// AlertRouterConfig configures an AlertRouter instance.
type AlertRouterConfig struct {
	Rules           *RuleSet
	Dispatcher      Dispatcher
	Clock           func() time.Time
	DigestBuffer    *DigestBuffer
	MaxDedupEntries int
}

type dedupEntry struct {
	expiresAt time.Time
	recorded  time.Time
}

type pendingDispatch struct {
	ruleID    string
	channel   bridge.Channel
	recipient string
	msg       bridge.EgressMessage
}

// AlertRouter evaluates AlertEvents against a validated RuleSet, enforcing quiet hours,
// cooldown deduplication, per-channel sliding-window rate limits, and digest aggregation.
type AlertRouter struct {
	mu              sync.RWMutex
	rules           *RuleSet
	dispatcher      Dispatcher
	clock           func() time.Time
	digest          *DigestBuffer
	maxDedupEntries int
	dedup           map[string]dedupEntry
	rateBuckets     map[string][]time.Time
}

// NewAlertRouter constructs an AlertRouter, failing closed on nil dispatcher or invalid rules.
func NewAlertRouter(cfg AlertRouterConfig) (*AlertRouter, error) {
	if cfg.Dispatcher == nil {
		return nil, errfmt.Errorf(errMsgNilDispatcher)
	}
	rs := cfg.Rules
	if rs == nil {
		rs = &RuleSet{}
	}
	if err := rs.Validate(); err != nil {
		return nil, errfmt.Errorf(errFmtRouterInvalidRules, err)
	}

	clockFn := cfg.Clock
	if clockFn == nil {
		clockFn = func() time.Time { return time.Now().UTC() }
	}
	maxDedup := cfg.MaxDedupEntries
	if maxDedup <= 0 {
		maxDedup = DefaultMaxDedupEntries
	}
	digestBuf := cfg.DigestBuffer
	if digestBuf == nil && rs.DigestEnabled {
		digestBuf = NewDigestBuffer(DefaultDigestMaxEvents)
	}

	return &AlertRouter{
		rules:           cloneRuleSet(rs),
		dispatcher:      cfg.Dispatcher,
		clock:           clockFn,
		digest:          digestBuf,
		maxDedupEntries: maxDedup,
		dedup:           make(map[string]dedupEntry),
		rateBuckets:     make(map[string][]time.Time),
	}, nil
}

// UpdateRules validates and atomically swaps the active RuleSet.
func (r *AlertRouter) UpdateRules(rs *RuleSet) error {
	if err := rs.Validate(); err != nil {
		return errfmt.Errorf(errFmtUpdateRules, err)
	}
	cloned := cloneRuleSet(rs)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules = cloned
	if cloned.DigestEnabled && r.digest == nil {
		r.digest = NewDigestBuffer(DefaultDigestMaxEvents)
	}
	return nil
}

// DigestBuffer returns the router's digest buffer, or nil if digest aggregation is disabled.
func (r *AlertRouter) DigestBuffer() *DigestBuffer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.digest
}

// Evaluate matches ev against all enabled rules, applies governance checks, and dispatches
// eligible messages through the configured Dispatcher.
func (r *AlertRouter) Evaluate(ctx context.Context, ev AlertEvent) DispatchReport {
	if ctx == nil {
		ctx = context.Background()
	}
	now := r.clock().UTC()
	if ev.Timestamp.IsZero() {
		ev.Timestamp = now
	}

	report := DispatchReport{EventID: ev.ID}
	var queue []pendingDispatch

	r.mu.Lock()
	matched := r.matchingRulesLocked(ev)
	report.MatchedRules = len(matched)
	for _, rule := range matched {
		r.evaluateRuleLocked(rule, ev, now, &report, &queue)
	}
	dispatcher := r.dispatcher
	r.mu.Unlock()

	for _, item := range queue {
		err := dispatcher.Dispatch(ctx, item.msg)
		outcome := ChannelOutcome{
			RuleID:    item.ruleID,
			Channel:   item.channel,
			Recipient: item.recipient,
			Status:    OutcomeSent,
		}
		if err != nil {
			outcome.Status = OutcomeFailed
			outcome.Error = err.Error()
			report.Failed++
		} else {
			report.Sent++
		}
		report.Outcomes = append(report.Outcomes, outcome)
	}
	return report
}

// FlushDigest dispatches all buffered digest events to ch/recipient and clears the buffer on success.
// Returns the number of flushed events, or (0, err) on dispatch failure (preserving buffered events).
func (r *AlertRouter) FlushDigest(ctx context.Context, ch bridge.Channel, recipient string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normCh := normalizeChannel(ch)
	if normCh == "" {
		return 0, errfmt.Errorf(errMsgFlushDigestEmptyChannel)
	}

	r.mu.RLock()
	digestBuf := r.digest
	dispatcher := r.dispatcher
	now := r.clock().UTC()
	r.mu.RUnlock()

	if digestBuf == nil {
		return 0, nil
	}
	events, dropped := digestBuf.Snapshot()
	if len(events) == 0 {
		return 0, nil
	}

	msg := FormatDigestMessage(normCh, recipient, now, events, dropped)
	if err := dispatcher.Dispatch(ctx, msg); err != nil {
		return 0, errfmt.Errorf(errFmtFlushDigestDispatch, normCh, err)
	}
	digestBuf.Clear()
	return len(events), nil
}

func (r *AlertRouter) matchingRulesLocked(ev AlertEvent) []AlertRule {
	if r.rules == nil {
		return nil
	}
	var matched []AlertRule
	for _, rule := range r.rules.Rules {
		if rule.Matches(ev) {
			matched = append(matched, rule)
		}
	}
	return matched
}

func (r *AlertRouter) evaluateRuleLocked(
	rule AlertRule,
	ev AlertEvent,
	now time.Time,
	report *DispatchReport,
	queue *[]pendingDispatch,
) {
	quietSuppressed, quietErr := checkQuietHours(rule.QuietHours, ev.Severity, now)
	if quietErr != nil {
		for _, ch := range rule.Channels {
			normCh := normalizeChannel(ch)
			report.Failed++
			report.Outcomes = append(report.Outcomes, ChannelOutcome{
				RuleID:    rule.ID,
				Channel:   normCh,
				Recipient: rule.RecipientFor(normCh),
				Status:    OutcomeFailed,
				Error:     quietErr.Error(),
			})
		}
		return
	}
	if quietSuppressed {
		if r.digest != nil {
			r.digest.Add(ev)
		}
		for _, ch := range rule.Channels {
			normCh := normalizeChannel(ch)
			report.SuppressedQuietHours++
			report.Outcomes = append(report.Outcomes, ChannelOutcome{
				RuleID:    rule.ID,
				Channel:   normCh,
				Recipient: rule.RecipientFor(normCh),
				Status:    OutcomeSuppressedQuietHours,
			})
		}
		return
	}

	for _, ch := range rule.Channels {
		r.evaluateChannelLocked(rule, normalizeChannel(ch), ev, now, report, queue)
	}
}

func (r *AlertRouter) evaluateChannelLocked(
	rule AlertRule,
	ch bridge.Channel,
	ev AlertEvent,
	now time.Time,
	report *DispatchReport,
	queue *[]pendingDispatch,
) {
	recipient := rule.RecipientFor(ch)
	if rule.Cooldown > 0 && r.isDuplicateLocked(rule.ID, ch, ev, now) {
		report.SuppressedDedup++
		report.Outcomes = append(report.Outcomes, ChannelOutcome{
			RuleID:    rule.ID,
			Channel:   ch,
			Recipient: recipient,
			Status:    OutcomeSuppressedDedup,
		})
		return
	}
	if rule.RateLimitPerHour > 0 && r.isRateLimitedLocked(rule.ID, ch, rule.RateLimitPerHour, now) {
		report.SuppressedRateLimit++
		report.Outcomes = append(report.Outcomes, ChannelOutcome{
			RuleID:    rule.ID,
			Channel:   ch,
			Recipient: recipient,
			Status:    OutcomeSuppressedRateLimit,
		})
		return
	}

	if rule.Cooldown > 0 {
		r.recordDedupLocked(rule.ID, ch, ev, now, rule.Cooldown)
	}
	if rule.RateLimitPerHour > 0 {
		r.recordRateHitLocked(rule.ID, ch, now)
	}
	*queue = append(*queue, pendingDispatch{
		ruleID:    rule.ID,
		channel:   ch,
		recipient: recipient,
		msg:       buildEgressMessage(rule.ID, ch, recipient, ev),
	})
}

func checkQuietHours(qh *QuietHours, sev Severity, now time.Time) (bool, error) {
	if qh == nil || !qh.Enabled {
		return false, nil
	}
	quiet, err := qh.IsQuiet(now)
	if err != nil {
		return false, err
	}
	if !quiet {
		return false, nil
	}
	if qh.BypassCritical && NormalizeSeverity(string(sev)) == SeverityCritical {
		return false, nil
	}
	return true, nil
}

func (r *AlertRouter) isDuplicateLocked(ruleID string, ch bridge.Channel, ev AlertEvent, now time.Time) bool {
	key := dedupCacheKey(ruleID, ch, ev)
	entry, ok := r.dedup[key]
	if !ok {
		return false
	}
	if !now.Before(entry.expiresAt) {
		delete(r.dedup, key)
		return false
	}
	return true
}

func (r *AlertRouter) recordDedupLocked(ruleID string, ch bridge.Channel, ev AlertEvent, now time.Time, cooldown time.Duration) {
	if len(r.dedup) >= r.maxDedupEntries {
		r.evictDedupLocked(now)
	}
	key := dedupCacheKey(ruleID, ch, ev)
	r.dedup[key] = dedupEntry{
		expiresAt: now.Add(cooldown),
		recorded:  now,
	}
}

func (r *AlertRouter) evictDedupLocked(now time.Time) {
	for k, entry := range r.dedup {
		if !now.Before(entry.expiresAt) {
			delete(r.dedup, k)
		}
	}
	if len(r.dedup) < r.maxDedupEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, entry := range r.dedup {
		if first || entry.recorded.Before(oldestTime) {
			oldestKey = k
			oldestTime = entry.recorded
			first = false
		}
	}
	if !first {
		delete(r.dedup, oldestKey)
	}
}

func (r *AlertRouter) isRateLimitedLocked(ruleID string, ch bridge.Channel, limit int, now time.Time) bool {
	key := rateBucketKey(ruleID, ch)
	pruned := pruneWindow(r.rateBuckets[key], now.Add(-rateLimitWindow))
	if len(pruned) == 0 {
		delete(r.rateBuckets, key)
		return false
	}
	r.rateBuckets[key] = pruned
	return len(pruned) >= limit
}

func (r *AlertRouter) recordRateHitLocked(ruleID string, ch bridge.Channel, now time.Time) {
	key := rateBucketKey(ruleID, ch)
	pruned := pruneWindow(r.rateBuckets[key], now.Add(-rateLimitWindow))
	r.rateBuckets[key] = append(pruned, now)
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	keep := 0
	for _, t := range ts {
		if t.After(cutoff) {
			ts[keep] = t
			keep++
		}
	}
	return ts[:keep]
}

func dedupCacheKey(ruleID string, ch bridge.Channel, ev AlertEvent) string {
	dk := strings.TrimSpace(ev.DedupKey)
	if dk == "" {
		dk = string(NormalizeEventKind(string(ev.Kind))) + ":" + strings.TrimSpace(ev.Title)
	}
	return strings.TrimSpace(ruleID) + keySeparator + string(ch) + keySeparator + dk
}

func rateBucketKey(ruleID string, ch bridge.Channel) string {
	return strings.TrimSpace(ruleID) + keySeparator + string(ch)
}

func buildEgressMessage(ruleID string, ch bridge.Channel, recipient string, ev AlertEvent) bridge.EgressMessage {
	meta := maps.Clone(ev.Metadata)
	if meta == nil {
		meta = make(map[string]string)
	}
	meta["rule_id"] = ruleID
	meta["severity"] = string(NormalizeSeverity(string(ev.Severity)))

	return bridge.EgressMessage{
		EventID:   ev.ID,
		Channel:   ch,
		Recipient: recipient,
		AgentID:   ev.AgentID,
		EventType: string(NormalizeEventKind(string(ev.Kind))),
		Summary:   strings.TrimSpace(ev.Title),
		Body:      ev.Body,
		Metadata:  meta,
		Timestamp: ev.Timestamp.UTC(),
	}
}

func cloneRuleSet(rs *RuleSet) *RuleSet {
	if rs == nil {
		return nil
	}
	out := &RuleSet{
		Version:       rs.Version,
		DigestEnabled: rs.DigestEnabled,
		Rules:         make([]AlertRule, len(rs.Rules)),
	}
	for i, rule := range rs.Rules {
		copied := rule
		copied.EventKinds = append([]EventKind(nil), rule.EventKinds...)
		copied.Channels = append([]bridge.Channel(nil), rule.Channels...)
		if len(rule.Recipients) > 0 {
			copied.Recipients = make(map[bridge.Channel]string, len(rule.Recipients))
			for k, v := range rule.Recipients {
				copied.Recipients[k] = v
			}
		}
		if rule.QuietHours != nil {
			qhCopy := *rule.QuietHours
			copied.QuietHours = &qhCopy
		}
		out.Rules[i] = copied
	}
	return out
}
