package inbox

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/decisioninbox"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"gopkg.in/yaml.v3"
)

// NewListCmd creates the 'inbox list' command that lists pending agent_instruction proposals.
func NewListCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewInboxListCommandBuilder()
	cli.RequireSession(cmd, true)
	cli.BindAsyncProgress(cmd, runInboxList)
	cli.AddCommonFlags(cmd)
	return cmd
}

func runInboxList(cmd *cobra.Command, _ []string) error {
	var flags clipkg.FlagBag
	statusFilter := flags.String(cmd, "status")
	personaFilter := flags.String(cmd, "persona")
	if err := flags.Err(); err != nil {
		return err
	}

	statusFilter = strings.ToLower(strings.TrimSpace(statusFilter))
	if statusFilter != "" && !isValidInboxStatus(statusFilter) {
		return errfmt.Errorf("invalid --status %q (allowed: proposed, pending, approved, rejected, applied, archived, cancelled)", statusFilter)
	}

	ctx, logger, err := cli.RequireContextAndLogger(cmd)
	if err != nil {
		return err
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := ctx.GetStorageContext()

	store, err := cli.GetObjectStorageForCommand(cmd, ctx.ProjectRoot)
	if err != nil {
		return errfmt.Newf("failed to get storage").Wrap(err)
	}

	// Build filter for agent_instruction objects
	filters := make(map[string]any)
	if statusFilter != "" {
		filters[objects.FieldKeyStatus] = statusFilter
	}
	if personaFilter != "" {
		filters[objects.FieldKeyTargetPersona] = personaFilter
	}

	listFilter := storage.ListFilter{
		Kind:    "agent_instruction",
		Filters: filters,
		SortBy:  objects.FieldKeyCreatedAt,
		SortAsc: false, // newest first
	}

	result, err := store.List(cmd.Context(), secCtx, storageCtx, listFilter)
	if err != nil {
		return errfmt.Newf("failed to query inbox").Wrap(err)
	}

	items := result.Objects

	// Sort by created_at descending (newest first) as backup
	sort.Slice(items, func(i, j int) bool {
		iTime, _ := items[i][objects.FieldKeyCreatedAt].(string)
		jTime, _ := items[j][objects.FieldKeyCreatedAt].(string)
		return iTime > jTime
	})

	var questions []decisioninbox.OpenQuestion
	if personaFilter == "" && (statusFilter == "" || statusFilter == objects.ObjectStatusOpen) {
		questions, err = decisioninbox.ListOpenQuestions(cmd.Context(), store)
		if err != nil {
			return errfmt.Newf("failed to query open questions").Wrap(err)
		}
	}

	return renderInboxListOutput(cmd, items, questions, logger)
}

func inboxListPayload(items []map[string]any, questions []decisioninbox.OpenQuestion) any {
	if len(questions) == 0 {
		return items
	}
	if len(items) == 0 {
		return questions
	}
	return map[string]any{
		"instructions": items,
		"questions":    questions,
	}
}

func renderInboxListOutput(cmd *cobra.Command, items []map[string]any, questions []decisioninbox.OpenQuestion, logger logging.Logger) error {
	format := cli.GetFormat(cmd)
	payload := inboxListPayload(items, questions)
	switch format {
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
	}

	// Table format (default)
	if len(items) == 0 && len(questions) == 0 {
		return cli.WriteOutput(cmd, []byte("Inbox is empty. No agent instructions pending.\n"))
	}

	logging.Fluent(logger).Info(fmt.Sprintf("Listed %d inbox items and %d open questions", len(items), len(questions))).Log()

	var b strings.Builder
	if len(items) > 0 {
		b.WriteString(formatInboxTable(items))
	}
	if len(questions) > 0 {
		if len(items) > 0 {
			b.WriteString("\n")
		}
		b.WriteString(formatOpenQuestionsSection(questions, time.Now().UTC()))
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}

const (
	inboxInstructionWidth = 40
	inboxListRuleWidth    = 120
)

var inboxListHeaders = []string{"ID", "STATUS", "PERSONA", "SESSION", "INSTRUCTION"}

func formatInboxTable(items []map[string]any) string {
	rows := make([][]string, 0, len(items))
	for _, item := range items {
		rows = append(rows, []string{
			objects.GetString(item, objects.FieldKeyID),
			objects.GetString(item, objects.FieldKeyStatus),
			objects.GetString(item, objects.FieldKeyTargetPersona),
			objects.GetString(item, objects.FieldKeySourceSession),
			strutil.TruncateRunes(objects.GetString(item, objects.FieldKeyInstruction), inboxInstructionWidth),
		})
	}
	table := strutil.Table{
		Headers:         inboxListHeaders,
		HeaderRule:      "─",
		HeaderRuleWidth: inboxListRuleWidth,
		Rows:            rows,
		Separator:       strutil.NarrowColumnSeparator,
		Widths:          []int{40, 12, 12, 40},
	}
	return table.String() + fmt.Sprintf("\n%d item(s)\n", len(items))
}

func formatOpenQuestionsSection(questions []decisioninbox.OpenQuestion, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Open Questions (%d):\n", len(questions))
	for _, q := range questions {
		seat := q.SeatID
		if seat == "" {
			seat = "(unspecified)"
		}
		fmt.Fprintf(&b, "  ID:             %s\n", q.ID)
		fmt.Fprintf(&b, "  Seat:           %s\n", seat)
		fmt.Fprintf(&b, "  Action Class:   %s\n", q.ActionClass)
		fmt.Fprintf(&b, "  Safety Class:   %s\n", q.SafetyClass)
		fmt.Fprintf(&b, "  Age:            %s\n", formatQuestionAge(q.CreatedAt, now))
		fmt.Fprintf(&b, "  Question:       %s\n", q.QuestionText)
		if len(q.Options) > 0 {
			fmt.Fprintf(&b, "  Options:        %s\n", strings.Join(q.Options, ", "))
		}
		if q.Recommendation != "" {
			fmt.Fprintf(&b, "  Recommendation: %s\n", q.Recommendation)
		}
		if q.DefaultOption != "" {
			fmt.Fprintf(&b, "  Default:        %s (deadline: %s)\n", q.DefaultOption, q.DefaultDeadline)
		}
		fmt.Fprintf(&b, "  Answer via:     %s\n\n", paths.CLIUsage("inbox", "answer", "--id", q.ID, "--answer", "<option>"))
	}
	return b.String()
}

func formatQuestionAge(createdAt string, now time.Time) string {
	s := strings.TrimSpace(createdAt)
	if s == "" {
		return "unknown"
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return "unknown"
		}
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func isValidInboxStatus(status string) bool {
	switch status {
	case "open", "proposed", "pending", "approved", "rejected", "applied", "archived", "cancelled", "draft", "active", "completed":
		return true
	default:
		return false
	}
}
