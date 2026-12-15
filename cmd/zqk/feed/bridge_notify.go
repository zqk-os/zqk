package feed

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge/notify"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	bridgeFlagRulesFile = "rules-file"
	bridgeFlagEvent     = "event"
	bridgeFlagSeverity  = "severity"
	bridgeFlagTitle     = "title"

	notifyTestDefaultTitle = "Bridge alert test"
	notifyTestEventPrefix  = "notify-test-"
	notifyTestAgentID      = "bridge_notify_test"
)

var (
	bridgeNotifyNow      = func() time.Time { return time.Now().UTC() }
	bridgeNotifyGetenv   = os.Getenv
	bridgeNotifyEgressFn = func() (*bridge.EgressRouter, []string, error) {
		return buildEgressRouterFromEnv(bridgeNotifyGetenv)
	}
)

// NewBridgeRulesCmd creates the bridge rules inspection subcommand.
func NewBridgeRulesCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeRulesCommandBuilder()
	cmd.RunE = runFeedBridgeRules
	return cmd
}

// NewBridgeNotifyTestCmd creates the bridge notify-test subcommand.
func NewBridgeNotifyTestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewFeedBridgeNotifyTestCommandBuilder()
	cmd.RunE = runFeedBridgeNotifyTest
	return cmd
}

type redactedAlertRuleSummary struct {
	ID               string             `json:"id"`
	Name             string             `json:"name,omitempty"`
	Enabled          bool               `json:"enabled"`
	EventKinds       []string           `json:"event_kinds"`
	MinSeverity      string             `json:"min_severity"`
	Channels         []string           `json:"channels"`
	Cooldown         string             `json:"cooldown,omitempty"`
	RateLimitPerHour int                `json:"rate_limit_per_hour,omitempty"`
	QuietHours       *notify.QuietHours `json:"quiet_hours,omitempty"`
}

type recordingAlertDispatcher struct {
	mu       sync.Mutex
	messages []bridge.EgressMessage
}

func (d *recordingAlertDispatcher) Dispatch(_ context.Context, msg bridge.EgressMessage) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.messages = append(d.messages, msg)
	return nil
}

func loadValidatedAlertRuleSet(rawPath string) (string, *notify.RuleSet, error) {
	rulesPath, err := resolveAlertRulesPath(rawPath, bridgeNotifyGetenv)
	if err != nil {
		return "", nil, err
	}
	if rulesPath == "" {
		return "", nil, errfmt.Errorf("missing required --%s (or %s environment variable)", bridgeFlagRulesFile, envBridgeAlertRulesFile)
	}
	rs, err := notify.LoadRuleSet(rulesPath)
	if err != nil {
		return "", nil, errfmt.Errorf("load alert rules: %s", bridge.RedactString(err.Error()))
	}
	return rulesPath, rs, nil
}

func summarizeAlertRules(rs *notify.RuleSet) ([]redactedAlertRuleSummary, int) {
	summaries := make([]redactedAlertRuleSummary, 0, len(rs.Rules))
	enabledCount := 0
	for _, rule := range rs.Rules {
		if rule.Enabled {
			enabledCount++
		}
		kinds := make([]string, 0, len(rule.EventKinds))
		for _, k := range rule.EventKinds {
			kinds = append(kinds, string(notify.NormalizeEventKind(string(k))))
		}
		channels := make([]string, 0, len(rule.Channels))
		for _, ch := range rule.Channels {
			channels = append(channels, strings.ToLower(strings.TrimSpace(string(ch))))
		}
		item := redactedAlertRuleSummary{
			ID:               strings.TrimSpace(rule.ID),
			Name:             bridge.RedactString(strings.TrimSpace(rule.Name)),
			Enabled:          rule.Enabled,
			EventKinds:       kinds,
			MinSeverity:      string(notify.NormalizeSeverity(string(rule.MinSeverity))),
			Channels:         channels,
			RateLimitPerHour: rule.RateLimitPerHour,
		}
		if rule.Cooldown > 0 {
			item.Cooldown = rule.Cooldown.String()
		}
		if rule.QuietHours != nil {
			qhCopy := *rule.QuietHours
			item.QuietHours = &qhCopy
		}
		summaries = append(summaries, item)
	}
	return summaries, enabledCount
}

func runFeedBridgeRules(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, _ *cli.Processor) error {
		var flags clipkg.FlagBag
		rawRulesFile := flags.String(cmd, bridgeFlagRulesFile)
		if err := flags.Err(); err != nil {
			return err
		}

		rulesPath, rs, err := loadValidatedAlertRuleSet(rawRulesFile)
		if err != nil {
			return err
		}

		summaries, enabledCount := summarizeAlertRules(rs)
		out := map[string]any{
			"rules_file":           bridge.RedactString(rulesPath),
			"version":              rs.Version,
			"digest_enabled":       rs.DigestEnabled,
			"total_rules":          len(summaries),
			"enabled_rules":        enabledCount,
			"credentials_redacted": true,
			"rules":                summaries,
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func validateNotifyTestEventKind(raw string) (notify.EventKind, error) {
	kind := notify.NormalizeEventKind(raw)
	if !kind.Valid() || kind == notify.EventKindWildcard {
		return "", errfmt.Errorf("invalid --%s %q: must be a concrete event kind", bridgeFlagEvent, raw)
	}
	return kind, nil
}

func redactDispatchOutcomes(outcomes []notify.ChannelOutcome) []notify.ChannelOutcome {
	if len(outcomes) == 0 {
		return nil
	}
	out := make([]notify.ChannelOutcome, len(outcomes))
	for i, o := range outcomes {
		o.Recipient = bridge.RedactString(o.Recipient)
		if o.Error != "" {
			o.Error = bridge.RedactString(o.Error)
		}
		out[i] = o
	}
	return out
}

func resolveNotifyTestDispatcher(dryRun bool) (notify.Dispatcher, error) {
	if dryRun {
		return &recordingAlertDispatcher{}, nil
	}
	egressRouter, _, err := bridgeNotifyEgressFn()
	if err != nil {
		return nil, errfmt.Errorf("bridge notify-test egress: %s", bridge.RedactString(err.Error()))
	}
	if egressRouter == nil {
		return nil, errfmt.Errorf("no outbound bridge egress channels configured; set ZQK_BRIDGE_* egress credentials or pass --%s", bridgeFlagDryRun)
	}
	return notify.NewEgressRouterDispatcher(egressRouter), nil
}

func runFeedBridgeNotifyTest(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		rawRulesFile := flags.String(cmd, bridgeFlagRulesFile)
		rawEvent := flags.String(cmd, bridgeFlagEvent)
		rawSeverity := flags.String(cmd, bridgeFlagSeverity)
		rawTitle := flags.String(cmd, bridgeFlagTitle)
		dryRun := flags.Bool(cmd, bridgeFlagDryRun)
		if err := flags.Err(); err != nil {
			return err
		}

		rulesPath, rs, err := loadValidatedAlertRuleSet(rawRulesFile)
		if err != nil {
			return err
		}
		evKind, err := validateNotifyTestEventKind(rawEvent)
		if err != nil {
			return err
		}
		sev, err := notify.ParseSeverity(rawSeverity)
		if err != nil {
			return errfmt.Errorf("invalid --%s %q: must be info, warning, or critical", bridgeFlagSeverity, rawSeverity)
		}
		title := strings.TrimSpace(rawTitle)
		if title == "" {
			title = notifyTestDefaultTitle
		}

		dispatcher, err := resolveNotifyTestDispatcher(dryRun)
		if err != nil {
			return err
		}
		router, err := notify.NewAlertRouter(notify.AlertRouterConfig{
			Rules:      rs,
			Dispatcher: dispatcher,
			Clock:      bridgeNotifyNow,
		})
		if err != nil {
			return errfmt.Errorf("initialize alert router: %s", bridge.RedactString(err.Error()))
		}

		now := bridgeNotifyNow().UTC()
		ev := notify.AlertEvent{
			ID:        notifyTestEventPrefix + strconv.FormatInt(now.UnixNano(), 10),
			Kind:      evKind,
			Severity:  sev,
			Title:     title,
			Body:      title,
			AgentID:   notifyTestAgentID,
			Timestamp: now,
		}
		report := router.Evaluate(proc.OperationContext(), ev)
		redactedOutcomes := redactDispatchOutcomes(report.Outcomes)

		out := map[string]any{
			"rules_file":             bridge.RedactString(rulesPath),
			"dry_run":                dryRun,
			"event_id":               report.EventID,
			"event_kind":             string(evKind),
			"severity":               string(sev),
			"title":                  bridge.RedactString(title),
			"matched_rules":          report.MatchedRules,
			"sent":                   report.Sent,
			"suppressed_quiet_hours": report.SuppressedQuietHours,
			"suppressed_dedup":       report.SuppressedDedup,
			"suppressed_rate_limit":  report.SuppressedRateLimit,
			"failed":                 report.Failed,
			"credentials_redacted":   true,
		}
		if len(redactedOutcomes) > 0 {
			out["outcomes"] = redactedOutcomes
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}
