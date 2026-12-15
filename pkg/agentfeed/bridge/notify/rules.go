package notify

import (
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Severity represents the urgency level of an outbound alert event.
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"

	severityRankInvalid  = 0
	severityRankInfo     = 1
	severityRankWarning  = 2
	severityRankCritical = 3

	errFmtInvalidSeverity           = "notify: invalid severity %q"
	errFmtQuietHoursStartOutOfRange = "notify: quiet_hours start_hour %d out of range [%d..%d]"
	errFmtQuietHoursEndOutOfRange   = "notify: quiet_hours end_hour %d out of range [%d..%d]"
	errFmtQuietHoursSameHour        = "notify: quiet_hours start_hour and end_hour must differ when enabled (%d)"
	errFmtQuietHoursInvalidTZ       = "notify: invalid quiet_hours timezone %q: %w"
	errFmtQuietHoursLoadTZ          = "notify: load quiet_hours timezone %q: %w"
	errMsgRuleMissingID             = "notify: alert rule missing id"
	errFmtRuleMissingEventKind      = "notify: rule %q must specify at least one event kind"
	errFmtRuleInvalidEventKind      = "notify: rule %q has invalid event kind %q"
	errFmtRuleInvalidMinSeverity    = "notify: rule %q has invalid min_severity %q"
	errFmtRuleMissingChannel        = "notify: rule %q must specify at least one channel"
	errFmtRuleNegativeCooldown      = "notify: rule %q has negative cooldown %s"
	errFmtRuleNegativeRateLimit     = "notify: rule %q has negative rate_limit_per_hour %d"
	errFmtRuleWrap                  = "notify: rule %q: %w"
	errFmtRuleEmptyChannel          = "notify: rule %q contains empty channel"
	errFmtRuleDuplicateChannel      = "notify: rule %q contains duplicate channel %q"
	errMsgNilRuleSet                = "notify: nil ruleset"
	errFmtDuplicateRuleID           = "notify: duplicate rule id %q"
)

var severityRanks = map[Severity]int{
	SeverityInfo:     severityRankInfo,
	SeverityWarning:  severityRankWarning,
	SeverityCritical: severityRankCritical,
}

// NormalizeSeverity trims and lowercases a raw severity string.
func NormalizeSeverity(raw string) Severity {
	return Severity(strings.ToLower(strings.TrimSpace(raw)))
}

// ParseSeverity parses and validates a severity level, failing closed on unknown values.
func ParseSeverity(raw string) (Severity, error) {
	sev := NormalizeSeverity(raw)
	if !sev.Valid() {
		return "", errfmt.Errorf(errFmtInvalidSeverity, raw)
	}
	return sev, nil
}

// Valid reports whether s is a recognized severity level.
func (s Severity) Valid() bool {
	_, ok := severityRanks[s]
	return ok
}

// Rank returns the ordinal urgency rank for s, or 0 if invalid.
func (s Severity) Rank() int {
	return severityRanks[s]
}

// AtLeast reports whether s meets or exceeds minSeverity.
func (s Severity) AtLeast(minSeverity Severity) bool {
	sRank := s.Rank()
	mRank := minSeverity.Rank()
	return sRank > severityRankInvalid && mRank > severityRankInvalid && sRank >= mRank
}

// EventKind classifies an alertable operational event.
type EventKind string

const (
	EventKindPRMerged         EventKind = "pr_merged"
	EventKindReleaseComplete  EventKind = "release_complete"
	EventKindGateBlocked      EventKind = "gate_blocked"
	EventKindApprovalRequired EventKind = "approval_required"
	EventKindDaemonUnhealthy  EventKind = "daemon_unhealthy"
	EventKindDigestSummary    EventKind = "digest_summary"
	EventKindWildcard         EventKind = "*"
)

var validEventKinds = map[EventKind]struct{}{
	EventKindPRMerged:         {},
	EventKindReleaseComplete:  {},
	EventKindGateBlocked:      {},
	EventKindApprovalRequired: {},
	EventKindDaemonUnhealthy:  {},
	EventKindDigestSummary:    {},
	EventKindWildcard:         {},
}

// NormalizeEventKind trims and lowercases a raw event kind string.
func NormalizeEventKind(raw string) EventKind {
	return EventKind(strings.ToLower(strings.TrimSpace(raw)))
}

// Valid reports whether k is a supported EventKind.
func (k EventKind) Valid() bool {
	_, ok := validEventKinds[k]
	return ok
}

// AlertEvent is a vendor-neutral operational event evaluated against alert rules.
type AlertEvent struct {
	ID        string            `json:"id,omitempty" yaml:"id,omitempty"`
	Kind      EventKind         `json:"kind" yaml:"kind"`
	Severity  Severity          `json:"severity" yaml:"severity"`
	Title     string            `json:"title" yaml:"title"`
	Body      string            `json:"body,omitempty" yaml:"body,omitempty"`
	DedupKey  string            `json:"dedup_key,omitempty" yaml:"dedup_key,omitempty"`
	AgentID   string            `json:"agent_id,omitempty" yaml:"agent_id,omitempty"`
	Metadata  map[string]string `json:"metadata,omitempty" yaml:"metadata,omitempty"`
	Timestamp time.Time         `json:"timestamp,omitempty" yaml:"timestamp,omitempty"`
}

const (
	minHourOfDay    = 0
	maxHourOfDay    = 23
	defaultTimezone = "UTC"
)

// QuietHours defines a daily suppression window in an IANA timezone.
// Wrap-around windows (e.g. StartHour=22, EndHour=7) are supported.
type QuietHours struct {
	Enabled        bool   `json:"enabled" yaml:"enabled"`
	StartHour      int    `json:"start_hour" yaml:"start_hour"`
	EndHour        int    `json:"end_hour" yaml:"end_hour"`
	Timezone       string `json:"timezone,omitempty" yaml:"timezone,omitempty"`
	BypassCritical bool   `json:"bypass_critical" yaml:"bypass_critical"`
}

// Validate checks quiet-hours bounds and timezone validity, failing closed on invalid settings.
func (q *QuietHours) Validate() error {
	if q == nil {
		return nil
	}
	if q.StartHour < minHourOfDay || q.StartHour > maxHourOfDay {
		return errfmt.Errorf(errFmtQuietHoursStartOutOfRange, q.StartHour, minHourOfDay, maxHourOfDay)
	}
	if q.EndHour < minHourOfDay || q.EndHour > maxHourOfDay {
		return errfmt.Errorf(errFmtQuietHoursEndOutOfRange, q.EndHour, minHourOfDay, maxHourOfDay)
	}
	if q.Enabled && q.StartHour == q.EndHour {
		return errfmt.Errorf(errFmtQuietHoursSameHour, q.StartHour)
	}
	tz := strings.TrimSpace(q.Timezone)
	if tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			return errfmt.Errorf(errFmtQuietHoursInvalidTZ, tz, err)
		}
	}
	return nil
}

// IsQuiet reports whether now falls within the configured quiet-hours window.
func (q *QuietHours) IsQuiet(now time.Time) (bool, error) {
	if q == nil || !q.Enabled {
		return false, nil
	}
	if err := q.Validate(); err != nil {
		return false, err
	}
	tz := strings.TrimSpace(q.Timezone)
	if tz == "" {
		tz = defaultTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return false, errfmt.Errorf(errFmtQuietHoursLoadTZ, tz, err)
	}
	hour := now.In(loc).Hour()
	if q.StartHour < q.EndHour {
		return hour >= q.StartHour && hour < q.EndHour, nil
	}
	// Wrap-around window (e.g., 22:00 through 07:00).
	return hour >= q.StartHour || hour < q.EndHour, nil
}

// AlertRule defines matching criteria, target channels, throttling, and quiet hours for alerts.
type AlertRule struct {
	ID               string                    `json:"id" yaml:"id"`
	Name             string                    `json:"name,omitempty" yaml:"name,omitempty"`
	Enabled          bool                      `json:"enabled" yaml:"enabled"`
	EventKinds       []EventKind               `json:"event_kinds" yaml:"event_kinds"`
	MinSeverity      Severity                  `json:"min_severity" yaml:"min_severity"`
	Channels         []bridge.Channel          `json:"channels" yaml:"channels"`
	Recipients       map[bridge.Channel]string `json:"recipients,omitempty" yaml:"recipients,omitempty"`
	Cooldown         time.Duration             `json:"cooldown,omitempty" yaml:"cooldown,omitempty"`
	RateLimitPerHour int                       `json:"rate_limit_per_hour,omitempty" yaml:"rate_limit_per_hour,omitempty"`
	QuietHours       *QuietHours               `json:"quiet_hours,omitempty" yaml:"quiet_hours,omitempty"`
}

// Validate verifies rule invariants and fails closed on any malformed configuration.
func (r AlertRule) Validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return errfmt.Errorf(errMsgRuleMissingID)
	}
	if len(r.EventKinds) == 0 {
		return errfmt.Errorf(errFmtRuleMissingEventKind, r.ID)
	}
	for _, kind := range r.EventKinds {
		if !NormalizeEventKind(string(kind)).Valid() {
			return errfmt.Errorf(errFmtRuleInvalidEventKind, r.ID, kind)
		}
	}
	if !NormalizeSeverity(string(r.MinSeverity)).Valid() {
		return errfmt.Errorf(errFmtRuleInvalidMinSeverity, r.ID, r.MinSeverity)
	}
	if len(r.Channels) == 0 {
		return errfmt.Errorf(errFmtRuleMissingChannel, r.ID)
	}
	if err := validateRuleChannels(r.ID, r.Channels); err != nil {
		return err
	}
	if r.Cooldown < 0 {
		return errfmt.Errorf(errFmtRuleNegativeCooldown, r.ID, r.Cooldown)
	}
	if r.RateLimitPerHour < 0 {
		return errfmt.Errorf(errFmtRuleNegativeRateLimit, r.ID, r.RateLimitPerHour)
	}
	if err := r.QuietHours.Validate(); err != nil {
		return errfmt.Errorf(errFmtRuleWrap, r.ID, err)
	}
	return nil
}

func validateRuleChannels(ruleID string, channels []bridge.Channel) error {
	seen := make(map[bridge.Channel]struct{}, len(channels))
	for _, raw := range channels {
		ch := normalizeChannel(raw)
		if ch == "" {
			return errfmt.Errorf(errFmtRuleEmptyChannel, ruleID)
		}
		if _, dup := seen[ch]; dup {
			return errfmt.Errorf(errFmtRuleDuplicateChannel, ruleID, ch)
		}
		seen[ch] = struct{}{}
	}
	return nil
}

// Matches reports whether an enabled rule matches ev by event kind and minimum severity.
func (r AlertRule) Matches(ev AlertEvent) bool {
	if !r.Enabled {
		return false
	}
	evSev := NormalizeSeverity(string(ev.Severity))
	minSev := NormalizeSeverity(string(r.MinSeverity))
	if !evSev.AtLeast(minSev) {
		return false
	}
	evKind := NormalizeEventKind(string(ev.Kind))
	if !evKind.Valid() || evKind == EventKindWildcard {
		return false
	}
	for _, candidate := range r.EventKinds {
		norm := NormalizeEventKind(string(candidate))
		if norm == EventKindWildcard || norm == evKind {
			return true
		}
	}
	return false
}

// RecipientFor resolves the configured recipient for channel, handling case normalization.
func (r AlertRule) RecipientFor(ch bridge.Channel) string {
	if len(r.Recipients) == 0 {
		return ""
	}
	norm := normalizeChannel(ch)
	if v, ok := r.Recipients[norm]; ok {
		return strings.TrimSpace(v)
	}
	for k, v := range r.Recipients {
		if normalizeChannel(k) == norm {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// RuleSet is a versioned collection of AlertRules and digest configuration.
type RuleSet struct {
	Version       int         `json:"version,omitempty" yaml:"version,omitempty"`
	DigestEnabled bool        `json:"digest_enabled,omitempty" yaml:"digest_enabled,omitempty"`
	Rules         []AlertRule `json:"rules" yaml:"rules"`
}

// Validate checks every rule in the set and rejects duplicate rule IDs.
func (rs *RuleSet) Validate() error {
	if rs == nil {
		return errfmt.Errorf(errMsgNilRuleSet)
	}
	seenIDs := make(map[string]struct{}, len(rs.Rules))
	for _, rule := range rs.Rules {
		if err := rule.Validate(); err != nil {
			return err
		}
		id := strings.TrimSpace(rule.ID)
		if _, exists := seenIDs[id]; exists {
			return errfmt.Errorf(errFmtDuplicateRuleID, id)
		}
		seenIDs[id] = struct{}{}
	}
	return nil
}

func normalizeChannel(ch bridge.Channel) bridge.Channel {
	return bridge.Channel(strings.ToLower(strings.TrimSpace(string(ch))))
}
