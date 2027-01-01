package inbox

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
	"gopkg.in/yaml.v3"
)

// NewLookupCmd creates the 'inbox lookup' command.
func NewLookupCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxLookupCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runInboxLookup)
	cli.AddCommonFlags(cmd)
	return cmd
}

// NewAskCmd creates the 'inbox ask' command.
func NewAskCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxAskCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runInboxAsk)
	cli.AddCommonFlags(cmd)
	return cmd
}

// NewAnswerCmd creates the 'inbox answer' command.
func NewAnswerCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxAnswerCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runInboxAnswer)
	cli.AddCommonFlags(cmd)
	return cmd
}

// NewRevokeCmd creates the 'inbox revoke' command.
func NewRevokeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxRevokeCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runInboxRevoke)
	cli.AddCommonFlags(cmd)
	return cmd
}

// NewApplyDefaultsCmd creates the 'inbox apply-defaults' command.
func NewApplyDefaultsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxApplyDefaultsCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.BindAsyncProgress(cmd, runInboxApplyDefaults)
	cli.AddCommonFlags(cmd)
	return cmd
}

func defaultProjectScope(projectFlag, projectRoot string) string {
	if p := strings.TrimSpace(projectFlag); p != "" {
		return p
	}
	if r := strings.TrimSpace(projectRoot); r != "" {
		return filepath.Base(r)
	}
	return ""
}

func renderStructuredOrText(cmd *cobra.Command, payload any, text string) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON:
		data, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return errfmt.Newf("failed to marshal results").Wrap(err)
		}
		return cli.WriteOutput(cmd, data)
	case cli.FormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return errfmt.Newf("failed to marshal results").Wrap(err)
		}
		return cli.WriteOutput(cmd, data)
	default:
		return cli.WriteOutput(cmd, []byte(text))
	}
}

func resolveInboxStore(cmd *cobra.Command, flags *clipkg.FlagBag) (*cli.Context, storage.ObjectStorageProvider, error) {
	if flags != nil {
		if err := flags.Err(); err != nil {
			return nil, nil, err
		}
	}
	ctx, _, err := cli.RequireContextAndLogger(cmd)
	if err != nil {
		return nil, nil, err
	}
	store, err := cli.GetObjectStorageForCommand(cmd, ctx.ProjectRoot)
	if err != nil {
		return nil, nil, errfmt.Newf("failed to get storage").Wrap(err)
	}
	return ctx, store, nil
}

func runInboxLookup(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	actionClass := flags.String(cmd, "action-class")
	projectFlag := flags.String(cmd, "project")
	seatID := flags.String(cmd, "seat")
	ctx, store, err := resolveInboxStore(cmd, &flags)
	if err != nil {
		return err
	}

	decisions, err := decisioninbox.LookupDecisions(cmd.Context(), store, decisioninbox.LookupQuery{
		ActionClass:  actionClass,
		ProjectScope: defaultProjectScope(projectFlag, ctx.ProjectRoot),
		SeatID:       seatID,
		Now:          time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	var b strings.Builder
	if len(decisions) == 0 {
		b.WriteString("No standing decisions found.\n")
	} else {
		for _, d := range decisions {
			fmt.Fprintf(&b, "%s  [%s]  answer=%s  project=%s  expires=%s\n",
				d.ID, d.ActionClass, d.Answer, d.ProjectScope, d.ExpiresAt)
		}
	}
	return renderStructuredOrText(cmd, decisions, b.String())
}

func runInboxAsk(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	questionText := flags.String(cmd, "question")
	actionClass := flags.String(cmd, "action-class")
	safetyClass := flags.String(cmd, "safety-class")
	projectFlag := flags.String(cmd, "project")
	seatID := flags.String(cmd, "seat")
	options := flags.StringSlice(cmd, "option")
	checked := flags.StringSlice(cmd, "checked")
	recommendation := flags.String(cmd, "recommendation")
	defaultOpt := flags.String(cmd, "default-option")
	defaultDeadline := flags.String(cmd, "default-deadline")
	cite := flags.String(cmd, "cite")
	force := flags.Bool(cmd, "force")
	ctx, store, err := resolveInboxStore(cmd, &flags)
	if err != nil {
		return err
	}

	res, err := decisioninbox.AskQuestion(cmd.Context(), store, decisioninbox.AskInput{
		QuestionText:     questionText,
		ActionClass:      actionClass,
		SafetyClass:      safetyClass,
		ProjectScope:     defaultProjectScope(projectFlag, ctx.ProjectRoot),
		SeatID:           seatID,
		Options:          options,
		Checked:          checked,
		Recommendation:   recommendation,
		DefaultOption:    defaultOpt,
		DefaultDeadline:  defaultDeadline,
		CitedDecisionRef: cite,
		ForceAsk:         force,
		Now:              time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	var text string
	if res.Asked {
		text = fmt.Sprintf("Recorded question %s (action_class=%s)\n", res.QuestionID, actionClass)
	} else if res.ReusedDecision != nil {
		text = fmt.Sprintf("Reused standing decision %s -> %s (question not asked again)\n", res.ReusedDecision.ID, res.ReusedDecision.Answer)
	}
	return renderStructuredOrText(cmd, res, text)
}

func runInboxAnswer(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	qid := flags.String(cmd, "id")
	answer := flags.String(cmd, "answer")
	decidedBy := flags.String(cmd, "decided-by")
	projectFlag := flags.String(cmd, "project")
	seatScope := flags.StringSlice(cmd, "seat-scope")
	ttlStr := flags.String(cmd, "ttl")
	expiresAt := flags.String(cmd, "expires-at")
	delegation := flags.Bool(cmd, "delegation")
	delegatedTo := flags.StringSlice(cmd, "delegated-to")
	once := flags.Bool(cmd, "once")
	_, store, err := resolveInboxStore(cmd, &flags)
	if err != nil {
		return err
	}

	qidTrimmed := strings.TrimSpace(qid)
	var posID string
	if len(args) > 0 {
		posID = strings.TrimSpace(args[0])
	}
	if qidTrimmed != "" && posID != "" && qidTrimmed != posID {
		return errfmt.Errorf("conflicting question IDs: positional %q and --id %q", posID, qidTrimmed)
	}
	if qidTrimmed == "" {
		qidTrimmed = posID
	}
	if qidTrimmed == "" {
		return errfmt.Errorf("question_id is required (pass as positional argument or via --id)")
	}

	var ttl time.Duration
	if strings.TrimSpace(ttlStr) != "" {
		parsed, parseErr := time.ParseDuration(strings.TrimSpace(ttlStr))
		if parseErr != nil {
			return errfmt.Newf("invalid --ttl %q", ttlStr).Wrap(parseErr)
		}
		if parsed < 0 {
			return errfmt.Errorf("invalid --ttl %q: must be >= 0", ttlStr)
		}
		ttl = parsed
	}
	if cmd.Flags().Changed("ttl") && ttl == 0 && strings.TrimSpace(expiresAt) == "" {
		once = true
	}

	res, err := decisioninbox.AnswerQuestion(cmd.Context(), store, decisioninbox.AnswerInput{
		QuestionID:   qidTrimmed,
		Answer:       answer,
		DecidedBy:    decidedBy,
		ProjectScope: strings.TrimSpace(projectFlag),
		SeatScope:    seatScope,
		TTL:          ttl,
		ExpiresAt:    expiresAt,
		Delegation:   delegation,
		DelegatedTo:  delegatedTo,
		Once:         once,
		Now:          time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	var text string
	if res.Once {
		text = fmt.Sprintf("Answered %s (one-off, no standing decision minted)\n", res.QuestionID)
	} else {
		text = fmt.Sprintf("Answered %s -> minted standing decision %s (expires: %s)\n", res.QuestionID, res.DecisionID, res.ExpiresAt)
	}
	return renderStructuredOrText(cmd, res, text)
}

func runInboxRevoke(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	decID := flags.String(cmd, "id")
	revokedBy := flags.String(cmd, "revoked-by")
	reason := flags.String(cmd, "reason")
	_, store, err := resolveInboxStore(cmd, &flags)
	if err != nil {
		return err
	}

	if err := decisioninbox.RevokeDecision(cmd.Context(), store, decisioninbox.RevokeInput{
		DecisionID: decID,
		RevokedBy:  revokedBy,
		Reason:     reason,
		Now:        time.Now().UTC(),
	}); err != nil {
		return err
	}

	payload := map[string]any{"decision_id": decID, "revoked": true}
	return renderStructuredOrText(cmd, payload, fmt.Sprintf("Revoked standing decision %s\n", decID))
}

func runInboxApplyDefaults(cmd *cobra.Command, _ []string) error {
	_, store, err := resolveInboxStore(cmd, nil)
	if err != nil {
		return err
	}

	res, err := decisioninbox.ApplyExpiredDefaults(cmd.Context(), store, time.Now().UTC())
	if err != nil {
		return err
	}
	text := fmt.Sprintf("Applied %d default(s), skipped %d must-wait question(s)\n", len(res.Applied), len(res.SkippedMustWait))
	return renderStructuredOrText(cmd, res, text)
}
