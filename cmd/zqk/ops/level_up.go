package ops

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
)

const skillEvaluatorFallbackPrompt = "You are an evaluator of agent skill instructions. Score clarity, completeness, and kernel-policy alignment. Return concrete rewrite suggestions."

// NewLevelUpCmd creates the level-up command
func NewLevelUpCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewOpsLevelUpCommandBuilder()
	cmd.Long = strings.Join([]string{
		"Evaluate an agent skill's instructions for clarity, completeness, and kernel-policy alignment.",
		"",
		"Calls the configured LLM provider (set via LLM_PROVIDER, LLM_BASE_URL, LLM_CHAT_MODEL,",
		"and LLM_API_KEY for remote endpoints, or config/zqk.yaml) and prints a critique report.",
		"This command is read-only and does not modify the agent_skill object.",
		"Honors --timeout, ZQK_LLM_TIMEOUT, and LLM_TIMEOUT.",
	}, "\n")
	cmd.RunE = runLevelUp
	return cmd
}

func isLLMProviderConfigured(cfg *llm.Config) bool {
	if cfg == nil {
		return false
	}
	if strings.TrimSpace(cfg.APIKey) != "" {
		return true
	}
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" || llm.IsPublicCloudBaseURL(baseURL) {
		return false
	}
	return true
}

func runLevelUp(cmd *cobra.Command, args []string) error {
	if cmd == nil {
		return fmt.Errorf("ops level-up: command is nil")
	}
	if len(args) == 0 {
		return fmt.Errorf("ops level-up: skill ID is required")
	}
	skillID := strings.TrimSpace(args[0])
	if skillID == "" {
		return fmt.Errorf("ops level-up: skill ID is required")
	}
	ctx := concurrency.ContextOrBackground(cmd.Context())
	projectRoot := paths.ResolveProjectRoot(".")

	st, ok := cli.GetObjectStorageForProjectRoot(projectRoot)
	if !ok || st == nil {
		return fmt.Errorf("storage provider not initialized for project root: %s", projectRoot)
	}

	secCtx := pkgctx.GetSecurityContext(ctx)
	if secCtx == nil {
		secCtx = pkgctx.NewSecurityContext(pkgctx.SystemAccountID, []string{"system"}, []string{"*"})
	}

	obj, err := st.Read(ctx, secCtx, skillID)
	if err != nil {
		return fmt.Errorf("failed to fetch agent_skill %s: %w", skillID, err)
	}
	if obj == nil {
		return fmt.Errorf("agent_skill %s not found", skillID)
	}

	instructions, ok := obj[objects.FieldKeyInstructions].(string)
	if !ok || strings.TrimSpace(instructions) == "" {
		return fmt.Errorf("agent_skill %s does not contain valid instructions", skillID)
	}

	var scenarioSetPath string
	if flag := cmd.Flags().Lookup("scenario-set"); flag != nil {
		scenarioSetPath = strings.TrimSpace(flag.Value.String())
	}
	if scenarioSetPath != "" {
		return runLevelUpWithScenarioSet(cmd, skillID, instructions, scenarioSetPath)
	}

	cfg, err := resolveLevelUpLLMConfig(cmd, ctx, skillID)
	if err != nil {
		return err
	}
	return executeLevelUpLLM(cmd, ctx, st, secCtx, cfg, skillID, instructions)
}

func resolveLevelUpLLMConfig(cmd *cobra.Command, ctx context.Context, skillID string) (*llm.Config, error) {
	cfg := llm.DefaultConfig(ctx)
	if flag := cmd.Flags().Lookup("timeout"); flag != nil && flag.Changed {
		if flagTimeout, parseErr := cmd.Flags().GetDuration("timeout"); parseErr == nil && flagTimeout > 0 {
			cfg.ApplyTimeoutOverride(flagTimeout, llm.TimeoutSourceFlag)
		}
	}
	if !isLLMProviderConfigured(cfg) {
		starterTypes := strings.Join(eval.ListStarterRubricTypes(), ", ")
		exampleCmd := paths.CLIInvocation(fmt.Sprintf("ops level-up %s --scenario-set ./eval-scenarios", skillID))
		return nil, fmt.Errorf(
			"no LLM provider configured for ops level-up; configure LLM_PROVIDER, LLM_BASE_URL, LLM_CHAT_MODEL (and LLM_API_KEY for remote providers) or llm settings in config/zqk.yaml.\n"+
				"Alternatively, run rubric-based skill evaluation offline with --scenario-set <dir/file> (starter rubrics available: %s).\n"+
				"Example: %s",
			starterTypes, exampleCmd,
		)
	}
	return cfg, nil
}

func executeLevelUpLLM(
	cmd *cobra.Command,
	ctx context.Context,
	st storage.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	cfg *llm.Config,
	skillID, instructions string,
) error {
	displayProvider := strings.TrimSpace(cfg.Provider)
	if displayProvider == "" {
		displayProvider = "openai-compatible"
	}
	displayModel := strings.TrimSpace(cfg.ChatModel)
	if displayModel == "" {
		displayModel = "(default)"
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Evaluating skill: %s...\n", skillID)
	fmt.Fprintf(cmd.OutOrStdout(), "Path: kernel://agent_skill/%s\n", skillID)
	fmt.Fprintf(cmd.OutOrStdout(), "Provider: %s | Endpoint: %s | Model: %s\n\n", displayProvider, cfg.BaseURL, displayModel)

	client := llm.NewClient(ctx, cfg)
	if rc, ok := client.(*llm.ResilientClient); ok {
		rc.SetAllowMockFallback(false)
	}

	systemPrompt := loadSkillEvaluatorPrompt(ctx, st, secCtx)
	policyContext := loadActiveKernelPoliciesContext(ctx, st, secCtx)
	var promptBuilder strings.Builder
	fmt.Fprintf(&promptBuilder, "Evaluate the following agent skill instructions:\n\n%s", instructions)
	if policyContext != "" {
		fmt.Fprintf(&promptBuilder, "\n\nActive Kernel Policies (for kernel-policy alignment scoring):\n%s", policyContext)
	}

	resp, err := client.GenerateCompletion(ctx, promptBuilder.String(), systemPrompt)
	if err != nil {
		return fmt.Errorf("LLM evaluation failed: %w", err)
	}

	trimmedResp := strings.TrimSpace(resp)
	if trimmedResp == "" || trimmedResp == "[]" || llm.IsMockFallback(trimmedResp) {
		return fmt.Errorf("LLM evaluation returned no usable report (%q); verify provider configuration and model availability", trimmedResp)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "Optimization Report (skill evaluation):\n")
	fmt.Fprintf(cmd.OutOrStdout(), "--------------------------------------------------\n")
	fmt.Fprintf(cmd.OutOrStdout(), "%s\n", trimmedResp)
	fmt.Fprintf(cmd.OutOrStdout(), "\nSkill evaluation completed.\n")
	return nil
}

func loadActiveKernelPoliciesContext(ctx context.Context, st storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) string {
	if st == nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	listed, err := st.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindPolicy})
	if err != nil || listed == nil || len(listed.Objects) == 0 {
		return ""
	}
	const maxPolicies = 15
	var lines []string
	for _, pol := range listed.Objects {
		if len(lines) >= maxPolicies {
			break
		}
		status, _ := pol[objects.FieldKeyStatus].(string)
		if status != "" && status != objects.ObjectStatusActive && status != objects.ObjectStatusApproved {
			continue
		}
		id, _ := pol[objects.FieldKeyID].(string)
		title, _ := pol[objects.FieldKeyTitle].(string)
		desc, _ := pol[objects.FieldKeyDescription].(string)
		if len(desc) > 200 {
			desc = desc[:200] + "..."
		}
		if id != "" || title != "" {
			if desc != "" {
				lines = append(lines, fmt.Sprintf("- %s (%s): %s", id, title, strings.TrimSpace(desc)))
			} else {
				lines = append(lines, fmt.Sprintf("- %s (%s)", id, title))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func loadSkillEvaluatorPrompt(ctx context.Context, st storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) string {
	if st == nil {
		return skillEvaluatorFallbackPrompt
	}
	if ctx == nil {
		ctx = context.Background()
	}
	listed, err := st.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindPromptTemplate})
	if err != nil || listed == nil {
		return skillEvaluatorFallbackPrompt
	}
	for _, tmpl := range listed.Objects {
		title, _ := tmpl[objects.FieldKeyTitle].(string)
		lt := strings.ToLower(title)
		if !strings.Contains(lt, "evaluat") || !strings.Contains(lt, "skill") {
			continue
		}
		body, _ := tmpl[objects.FieldKeyPromptBody].(string)
		if strings.TrimSpace(body) != "" {
			return strings.TrimSpace(body)
		}
	}
	return skillEvaluatorFallbackPrompt
}

func runLevelUpWithScenarioSet(cmd *cobra.Command, skillID, instructions, scenarioSetPath string) error {
	set, err := eval.LoadScenarioSet(scenarioSetPath)
	if err != nil {
		return fmt.Errorf("ops level-up: failed to load scenario set %s: %w", scenarioSetPath, err)
	}

	skillHash := eval.HashSkillText(instructions)
	devScenarios := eval.FilterScenariosForPhase(set.Scenarios, false)
	heldOutExcluded := len(set.Scenarios) - len(devScenarios)

	rubricByID := make(map[string]eval.EvalRubric, len(set.Rubrics))
	for _, r := range set.Rubrics {
		rubricByID[r.ID] = r
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Evaluating skill: %s\n", skillID)
	fmt.Fprintf(out, "Skill Text Hash: %s\n", skillHash)
	fmt.Fprintf(out, "Scenario Set: %s (dev scenarios: %d, held-out excluded: %d)\n\n", scenarioSetPath, len(devScenarios), heldOutExcluded)

	if len(devScenarios) == 0 {
		return fmt.Errorf("ops level-up: scenario set %s has no development scenarios (all %d scenario(s) marked held_out)", scenarioSetPath, heldOutExcluded)
	}

	var allRows []eval.EvalResultRow
	for _, sc := range devScenarios {
		rubric, ok := rubricByID[sc.RubricID]
		if !ok {
			if starter, found := eval.GetStarterRubric(sc.RubricID); found {
				rubric = starter
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("ops level-up: scenario %s references unknown rubric %q (available starter rubrics: %s)",
				sc.ID, sc.RubricID, strings.Join(eval.ListStarterRubricTypes(), ", "))
		}

		runDir := set.BaseDir
		if strings.TrimSpace(sc.FixturesDir) != "" {
			if filepath.IsAbs(sc.FixturesDir) {
				runDir = sc.FixturesDir
			} else {
				runDir = filepath.Join(set.BaseDir, sc.FixturesDir)
			}
		}

		baselineHashes, hashErr := eval.ComputeDirectoryHashes(runDir, sc.ProtectedFiles)
		if hashErr != nil {
			return fmt.Errorf("ops level-up: scenario %s baseline hash error: %w", sc.ID, hashErr)
		}

		report, gradeErr := eval.GradeRunBlind(eval.BlindGradeRequest{
			RunDir:         runDir,
			BaselineDir:    runDir,
			BaselineHashes: baselineHashes,
			ScenarioID:     sc.ID,
			Rubric:         rubric,
		})
		if gradeErr != nil {
			return fmt.Errorf("ops level-up: scenario %s grading failed: %w", sc.ID, gradeErr)
		}

		rows := eval.AttachRunMetadata(report, 1, eval.EvalArmSkillText, fmt.Sprintf("run-%s-1", sc.ID), skillHash)
		allRows = append(allRows, rows...)

		status := "FAIL"
		if report.AllPassed {
			status = "PASS"
		}
		fmt.Fprintf(out, "  [%s] %s (%s) — %d/%d items passed (score: %.2f/5.0, critical failures: %d)\n",
			status, sc.ID, sc.Title, report.PassedItems, report.TotalItems, report.Score, report.CriticalFailures)
		for _, item := range report.Items {
			mark := "PASS"
			if !item.Pass {
				mark = "FAIL"
			}
			fmt.Fprintf(out, "    - [%s] %s (%s): %s\n", mark, item.ItemID, item.CheckType, item.Detail)
		}
	}

	exitEval := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
		Scenarios:        set.Scenarios,
		Rows:             allRows,
		CandidateArm:     eval.EvalArmSkillText,
		CurrentIteration: 1,
		FinalPhase:       false,
		Criteria:         eval.DefaultExitCriteriaConfig(),
	})
	fmt.Fprintf(out, "\nExit Criteria Status: %s (pass_rate=%.2f, critical_failures=%d)\n",
		exitEval.Reason, exitEval.CandidatePassRate, exitEval.CriticalFailures)
	return nil
}
