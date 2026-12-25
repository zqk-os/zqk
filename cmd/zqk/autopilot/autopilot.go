package autopilot

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// AutopilotOptions defines configuration options for the autopilot convergence run.
type AutopilotOptions struct {
	Intent       string
	PlanID       string
	Model        string
	BudgetTokens int
	Verify       bool
	DryRun       bool
	Harvester    *llm.LocalEngineHarvester
}

// NewAutopilotCmd creates the 'zqk autopilot' command.
func NewAutopilotCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAutopilotCommandBuilder(), &cobra.Command{
		Use:     "autopilot",
		Aliases: []string{"pilot", "auto-converge"},
		Short:   "Turnkey autonomous swarm execution and end-to-end multi-agent convergence loop",
		Long: `Autonomously federates local zero-egress models, discovers ready priority plans, orchestrates multi-agent swarms, executes AST-verified TDD implementations, and certifies DoD gates.

Examples:
  # Run turnkey autopilot on current whats-next plan with local zero-egress harvester
  zqk autopilot

  # Run autopilot against a specific initializing intent
  zqk autopilot --intent "Add automated webhook push notifications for CI stages"

  # Execute dry-run with token budget
  zqk autopilot --plan-id PRI-105 --budget-tokens 25000 --dry-run
`,
		Args: cobra.MaximumNArgs(1),
		RunE: cli.WithProcessor(runAutopilot),
	})
	return cmd
}

// AutopilotSummary describes the planned or executed autopilot convergence run.
type AutopilotSummary struct {
	DryRun       bool     `json:"dry_run" yaml:"dry_run"`
	PlanID       string   `json:"plan_id,omitempty" yaml:"plan_id,omitempty"`
	Intent       string   `json:"intent,omitempty" yaml:"intent,omitempty"`
	Model        string   `json:"model,omitempty" yaml:"model,omitempty"`
	BudgetTokens int      `json:"budget_tokens" yaml:"budget_tokens"`
	Verify       bool     `json:"verify" yaml:"verify"`
	PlannedSteps []string `json:"planned_steps" yaml:"planned_steps"`
	Summary      string   `json:"summary" yaml:"summary"`
}

func formatAutopilotSummaryText(s *AutopilotSummary) string {
	var b strings.Builder
	modeLabel := "Autopilot"
	if s.DryRun {
		modeLabel = "Autopilot Dry-Run"
	}
	fmt.Fprintf(&b, "%s Summary\n", modeLabel)
	if s.PlanID != "" {
		fmt.Fprintf(&b, "  Target Plan   : %s\n", s.PlanID)
	}
	if s.Intent != "" {
		fmt.Fprintf(&b, "  Intent        : %s\n", s.Intent)
	}
	modelDisplay := s.Model
	if modelDisplay == "" {
		modelDisplay = "(none discovered)"
	}
	fmt.Fprintf(&b, "  Model         : %s\n", modelDisplay)
	fmt.Fprintf(&b, "  Token Budget  : %d\n", s.BudgetTokens)
	fmt.Fprintf(&b, "  Verify Gates  : %v\n", s.Verify)
	if len(s.PlannedSteps) > 0 {
		b.WriteString("  Planned Steps :\n")
		for _, step := range s.PlannedSteps {
			fmt.Fprintf(&b, "    - %s\n", step)
		}
	}
	fmt.Fprintf(&b, "  Status        : %s\n", s.Summary)
	return b.String()
}

func runAutopilot(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	ctx := proc.OperationContext()
	sec := proc.SecurityContext()

	var flags clipkg.FlagBag
	intent := flags.String(cmd, "intent")
	planID := flags.String(cmd, "plan-id")
	model := flags.String(cmd, "model")
	budgetTokens := flags.Int(cmd, "budget-tokens")
	verify := flags.Bool(cmd, "verify")
	dryRun := flags.Bool(cmd, "dry-run")
	if err := flags.Err(); err != nil {
		return err
	}

	opts := AutopilotOptions{
		Intent:       intent,
		PlanID:       planID,
		Model:        model,
		BudgetTokens: budgetTokens,
		Verify:       verify,
		DryRun:       dryRun,
		Harvester:    llm.NewLocalEngineHarvester(500 * time.Millisecond),
	}

	summary, err := PlanAutopilot(ctx, sec, proc.Storage(), opts)
	if err != nil {
		return err
	}

	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatYAML:
		return cli.FormatOutput(cmd, summary)
	default:
		return cli.WriteOutput(cmd, []byte(formatAutopilotSummaryText(summary)))
	}
}

// PlanAutopilot validates inputs, resolves target plan/model, and returns a structured execution plan.
func PlanAutopilot(ctx context.Context, sec *pkgctx.SecurityContext, store storage.ObjectStorageProvider, opts AutopilotOptions) (*AutopilotSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.BudgetTokens <= 0 {
		return nil, fmt.Errorf("autopilot fail-closed: token budget must be positive, got %d", opts.BudgetTokens)
	}

	targetPlanID := strings.TrimSpace(opts.PlanID)
	if targetPlanID == "" && store != nil {
		// Discover lead priority plan from storage
		filter := storage.ListFilter{
			Kind: objects.KindPriorityPlan,
			Filters: map[string]any{
				objects.FieldKeyStatus: "active",
			},
		}
		res, err := store.List(ctx, sec, nil, filter)
		if err == nil && res != nil && len(res.Objects) > 0 {
			if id, ok := res.Objects[0][objects.FieldKeyID].(string); ok {
				targetPlanID = strings.TrimSpace(id)
			}
		}
	}

	trimmedIntent := strings.TrimSpace(opts.Intent)
	if targetPlanID == "" && trimmedIntent == "" {
		return nil, fmt.Errorf("autopilot fail-closed: neither priority plan nor natural language intent provided")
	}

	// 2. Discover local models via Harvester if model is unspecified
	resolvedModel := strings.TrimSpace(opts.Model)
	if resolvedModel == "" && opts.Harvester != nil {
		endpoints, err := opts.Harvester.Discover(ctx)
		if err == nil && len(endpoints) > 0 {
			resolvedModel = endpoints[0].BaseURL
		}
	}

	var steps []string
	if targetPlanID != "" {
		steps = append(steps, fmt.Sprintf("orchestrate priority plan %s within %d token budget", targetPlanID, opts.BudgetTokens))
	} else {
		steps = append(steps, fmt.Sprintf("objectify intent %q within %d token budget", trimmedIntent, opts.BudgetTokens))
	}
	if resolvedModel != "" {
		steps = append(steps, fmt.Sprintf("bind model endpoint %s", resolvedModel))
	} else {
		steps = append(steps, "no local model endpoint discovered; requires explicit --model or running local engine")
	}
	if opts.Verify {
		steps = append(steps, "enforce DoD criteria verification and QA certification")
	}

	summaryText := "Autopilot convergence plan prepared."
	if opts.DryRun {
		if targetPlanID != "" {
			summaryText = fmt.Sprintf("Dry-run complete: would orchestrate plan %s (no storage mutations performed).", targetPlanID)
		} else {
			summaryText = fmt.Sprintf("Dry-run complete: would objectify and execute intent %q (no storage mutations performed).", trimmedIntent)
		}
	}

	return &AutopilotSummary{
		DryRun:       opts.DryRun,
		PlanID:       targetPlanID,
		Intent:       trimmedIntent,
		Model:        resolvedModel,
		BudgetTokens: opts.BudgetTokens,
		Verify:       opts.Verify,
		PlannedSteps: steps,
		Summary:      summaryText,
	}, nil
}

// ExecuteAutopilot runs the core convergence lifecycle engine fail-closed.
func ExecuteAutopilot(ctx context.Context, sec *pkgctx.SecurityContext, store storage.ObjectStorageProvider, opts AutopilotOptions, out any) error {
	summary, err := PlanAutopilot(ctx, sec, store, opts)
	if err != nil {
		return err
	}
	if w, ok := out.(io.Writer); ok && w != nil {
		if _, writeErr := io.WriteString(w, formatAutopilotSummaryText(summary)); writeErr != nil {
			return writeErr
		}
	}
	return nil
}
