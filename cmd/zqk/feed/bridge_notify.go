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

	errFmtMissingRulesFile = "missing required --%s (or %s environment variable)"
	errFmtLoadAlertRules   = "load alert rules: %s"
	errFmtInvalidEventKind = "invalid --%s %q: must be a concrete event kind"
	errFmtNotifyTestEgress = "bridge notify-test egress: %s"
	errFmtNoEgressChannels = "no outbound bridge egress channels configured; set ZQK_BRIDGE_* egress credentials or pass --%s"
	errFmtInvalidSeverity  = "invalid --%s %q: must be info, warning, or critical"
	errFmtInitAlertRouter  = "initialize alert router: %s"

	bridgeOutKeyDigestEnabled        = "digest_enabled"
	bridgeOutKeyCredentialsRedacted  = "credentials_redacted"
	bridgeOutKeySuppressedQuietHours = "suppressed_quiet_hours"
	bridgeOutKeySuppressedDedup      = "suppressed_dedup"
	bridgeOutKeySuppressedRateLimit  = "suppressed_rate_limit"
)

var (
	bridgeNotifyNow      = func() time.Time { return time.Now().UTC() }
	bridgeNotifyGetenv   = os.Getenv
	bridgeNotifyEgressFn = func() (*bridge.EgressRouter, []string, error) {
		return buildEgressRouterWithStore(context.Background(), openDefaultBridgeSecretStore(), bridgeNotifyGetenv)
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
		return "", nil, errfmt.Errorf(errFmtMissingRulesFile, bridgeFlagRulesFile, envBridgeAlertRulesFile)
	}
	rs, err := notify.LoadRuleSet(rulesPath)
	if err != nil {
		return "", nil, errfmt.Errorf(errFmtLoadAlertRules, bridge.RedactString(err.Error()))
	}
	return rulesPath, rs, nil
}

func loadAlertRuleSetFromCmd(cmd *cobra.Command) (string, *notify.RuleSet, error) {
	var flags clipkg.FlagBag
	rawRulesFile := flags.String(cmd, bridgeFlagRulesFile)
	if err := flags.Err(); err != nil {
		return "", nil, err
	}
	return loadValidatedAlertRuleSet(rawRulesFile)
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
		rulesPath, rs, err := loadAlertRuleSetFromCmd(cmd)
		if err != nil {
			return err
		}

		summaries, enabledCount := summarizeAlertRules(rs)
		out := map[string]any{
			"rules_file":                    bridge.RedactString(rulesPath),
			"version":                       rs.Version,
			bridgeOutKeyDigestEnabled:       rs.DigestEnabled,
			"total_rules":                   len(summaries),
			"enabled_rules":                 enabledCount,
			bridgeOutKeyCredentialsRedacted: true,
			"rules":                         summaries,
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}

func validateNotifyTestEventKind(raw string) (notify.EventKind, error) {
	kind := notify.NormalizeEventKind(raw)
	if !kind.Valid() || kind == notify.EventKindWildcard {
		return "", errfmt.Errorf(errFmtInvalidEventKind, bridgeFlagEvent, raw)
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
		return nil, errfmt.Errorf(errFmtNotifyTestEgress, bridge.RedactString(err.Error()))
	}
	if egressRouter == nil {
		return nil, errfmt.Errorf(errFmtNoEgressChannels, bridgeFlagDryRun)
	}
	return notify.NewEgressRouterDispatcher(egressRouter), nil
}

type notifyTestFlags struct {
	eventKind notify.EventKind
	severity  notify.Severity
	title     string
	dryRun    bool
}

func parseNotifyTestFlags(cmd *cobra.Command) (notifyTestFlags, error) {
	var flags clipkg.FlagBag
	rawEvent := flags.String(cmd, bridgeFlagEvent)
	rawSeverity := flags.String(cmd, bridgeFlagSeverity)
	rawTitle := flags.String(cmd, bridgeFlagTitle)
	dryRun := flags.Bool(cmd, bridgeFlagDryRun)
	if err := flags.Err(); err != nil {
		return notifyTestFlags{}, err
	}

	evKind, err := validateNotifyTestEventKind(rawEvent)
	if err != nil {
		return notifyTestFlags{}, err
	}
	sev, err := notify.ParseSeverity(rawSeverity)
	if err != nil {
		return notifyTestFlags{}, errfmt.Errorf(errFmtInvalidSeverity, bridgeFlagSeverity, rawSeverity)
	}
	title := strings.TrimSpace(rawTitle)
	if title == "" {
		title = notifyTestDefaultTitle
	}
	return notifyTestFlags{
		eventKind: evKind,
		severity:  sev,
		title:     title,
		dryRun:    dryRun,
	}, nil
}

func runFeedBridgeNotifyTest(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		rulesPath, rs, err := loadAlertRuleSetFromCmd(cmd)
		if err != nil {
			return err
		}
		opts, err := parseNotifyTestFlags(cmd)
		if err != nil {
			return err
		}

		dispatcher, err := resolveNotifyTestDispatcher(opts.dryRun)
		if err != nil {
			return err
		}
		router, err := notify.NewAlertRouter(notify.AlertRouterConfig{
			Rules:      rs,
			Dispatcher: dispatcher,
			Clock:      bridgeNotifyNow,
		})
		if err != nil {
			return errfmt.Errorf(errFmtInitAlertRouter, bridge.RedactString(err.Error()))
		}

		now := bridgeNotifyNow().UTC()
		ev := notify.AlertEvent{
			ID:        notifyTestEventPrefix + strconv.FormatInt(now.UnixNano(), 10),
			Kind:      opts.eventKind,
			Severity:  opts.severity,
			Title:     opts.title,
			Body:      opts.title,
			AgentID:   notifyTestAgentID,
			Timestamp: now,
		}
		report := router.Evaluate(proc.OperationContext(), ev)
		redactedOutcomes := redactDispatchOutcomes(report.Outcomes)

		out := map[string]any{
			"rules_file":                     bridge.RedactString(rulesPath),
			"dry_run":                        opts.dryRun,
			"event_id":                       report.EventID,
			"event_kind":                     string(opts.eventKind),
			"severity":                       string(opts.severity),
			"title":                          bridge.RedactString(opts.title),
			"matched_rules":                  report.MatchedRules,
			"sent":                           report.Sent,
			bridgeOutKeySuppressedQuietHours: report.SuppressedQuietHours,
			bridgeOutKeySuppressedDedup:      report.SuppressedDedup,
			bridgeOutKeySuppressedRateLimit:  report.SuppressedRateLimit,
			"failed":                         report.Failed,
			bridgeOutKeyCredentialsRedacted:  true,
		}
		if len(redactedOutcomes) > 0 {
			out["outcomes"] = redactedOutcomes
		}
		return cli.FormatOutput(cmd, out)
	})(cmd, args)
}
