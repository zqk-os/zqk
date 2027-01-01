package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

func newParityCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalParityCommandBuilder(), &cobra.Command{
		RunE: runEvalParity,
	})
}

func newReduceCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewEvalReduceCommandBuilder(), &cobra.Command{
		RunE: runEvalReduce,
	})
}

func runEvalParity(cmd *cobra.Command, args []string) error {
	targetsFlag, err := cmd.Flags().GetString("targets")
	if err != nil {
		return errfmt.Errorf("failed to parse --targets: %w", err)
	}
	originalDir, err := cmd.Flags().GetString("original-dir")
	if err != nil {
		return errfmt.Errorf("failed to parse --original-dir: %w", err)
	}
	scenarioSetPath, err := cmd.Flags().GetString("scenario-set")
	if err != nil {
		return errfmt.Errorf("failed to parse --scenario-set: %w", err)
	}
	runsDir, err := cmd.Flags().GetString("runs-dir")
	if err != nil {
		return errfmt.Errorf("failed to parse --runs-dir: %w", err)
	}
	preparedFile, err := cmd.Flags().GetString("prepared-context-file")
	if err != nil {
		return errfmt.Errorf("failed to parse --prepared-context-file: %w", err)
	}
	minSamples, err := cmd.Flags().GetInt("min-samples")
	if err != nil {
		return errfmt.Errorf("failed to parse --min-samples: %w", err)
	}
	saveGate, err := cmd.Flags().GetBool("save-gate")
	if err != nil {
		return errfmt.Errorf("failed to parse --save-gate: %w", err)
	}
	formatFlag, err := cmd.Flags().GetString("format")
	if err != nil {
		return errfmt.Errorf("failed to parse --format: %w", err)
	}

	if strings.TrimSpace(targetsFlag) == "" {
		return errfmt.Errorf("--targets is required")
	}
	set, root, err := loadEvalScenarioSet(cmd, scenarioSetPath)
	if err != nil {
		return err
	}
	var preparedOverride string
	if strings.TrimSpace(preparedFile) != "" {
		data, readErr := fileutil.ReadFile(preparedFile)
		if readErr != nil {
			return errfmt.Errorf("failed to read --prepared-context-file %s: %w", preparedFile, readErr)
		}
		preparedOverride = string(data)
	}

	if strings.TrimSpace(originalDir) != "" {
		if _, statErr := fileutil.Stat(originalDir); statErr != nil {
			return errfmt.Errorf("--original-dir %q does not exist: %w", originalDir, statErr)
		}
	}

	rawTargets := splitCSVTargets(targetsFlag)
	specs := make([]eval.ParityObjectSpec, 0, len(rawTargets))
	for _, id := range rawTargets {
		spec, specErr := buildParityObjectSpec(cmd, root, id, originalDir, preparedOverride)
		if specErr != nil {
			return specErr
		}
		specs = append(specs, spec)
	}

	cfg := eval.DefaultParityEvalConfig()
	if minSamples > 0 {
		cfg.MinSampleSize = minSamples
	}
	cfg.RunsDir = strings.TrimSpace(runsDir)

	ctx := concurrency.ContextOrBackground(cmd.Context())
	report, err := eval.RunParityEvaluation(ctx, specs, set, cfg)
	if err != nil {
		return err
	}

	if saveGate {
		for _, res := range report.Results {
			rec := eval.NewParityGateRecord(res)
			if _, saveErr := eval.SaveParityGateRecord(root, rec); saveErr != nil {
				return saveErr
			}
		}
	}

	return renderParityReport(cmd.OutOrStdout(), formatFlag, report)
}

type evalReduceOptions struct {
	skillFlag         string
	scenarioSetPath   string
	baselineProbeOnly bool
	candidateFile     string
	runsDir           string
	repeats           int
	importedFlag      bool
	forceFlag         bool
	requireRunRecord  bool
	saveSnapshot      bool
	formatFlag        string
	validateOnly      bool
	printExample      bool
}

func parseEvalReduceOptions(cmd *cobra.Command) (evalReduceOptions, error) {
	var opts evalReduceOptions
	var err error
	if opts.skillFlag, err = cmd.Flags().GetString("skill"); err != nil {
		return opts, errfmt.Errorf("failed to parse --skill: %w", err)
	}
	if opts.scenarioSetPath, err = cmd.Flags().GetString("scenario-set"); err != nil {
		return opts, errfmt.Errorf("failed to parse --scenario-set: %w", err)
	}
	if opts.baselineProbeOnly, err = cmd.Flags().GetBool("baseline-probe"); err != nil {
		return opts, errfmt.Errorf("failed to parse --baseline-probe: %w", err)
	}
	if opts.candidateFile, err = cmd.Flags().GetString("candidate-file"); err != nil {
		return opts, errfmt.Errorf("failed to parse --candidate-file: %w", err)
	}
	if opts.runsDir, err = cmd.Flags().GetString("runs-dir"); err != nil {
		return opts, errfmt.Errorf("failed to parse --runs-dir: %w", err)
	}
	if opts.repeats, err = cmd.Flags().GetInt("repeats"); err != nil {
		return opts, errfmt.Errorf("failed to parse --repeats: %w", err)
	}
	if opts.importedFlag, err = cmd.Flags().GetBool("imported"); err != nil {
		return opts, errfmt.Errorf("failed to parse --imported: %w", err)
	}
	if opts.forceFlag, err = cmd.Flags().GetBool("force"); err != nil {
		return opts, errfmt.Errorf("failed to parse --force: %w", err)
	}
	if opts.saveSnapshot, err = cmd.Flags().GetBool("save-snapshot"); err != nil {
		return opts, errfmt.Errorf("failed to parse --save-snapshot: %w", err)
	}
	if opts.formatFlag, err = cmd.Flags().GetString("format"); err != nil {
		return opts, errfmt.Errorf("failed to parse --format: %w", err)
	}
	if opts.validateOnly, err = cmd.Flags().GetBool("validate-only"); err != nil {
		return opts, errfmt.Errorf("failed to parse --validate-only: %w", err)
	}
	if opts.printExample, err = cmd.Flags().GetBool("print-example"); err != nil {
		return opts, errfmt.Errorf("failed to parse --print-example: %w", err)
	}
	if opts.requireRunRecord, err = cmd.Flags().GetBool("require-run-record"); err != nil {
		return opts, errfmt.Errorf("failed to parse --require-run-record: %w", err)
	}
	return opts, nil
}

func runEvalReduce(cmd *cobra.Command, args []string) error {
	opts, err := parseEvalReduceOptions(cmd)
	if err != nil {
		return err
	}
	if opts.printExample {
		fmt.Fprint(cmd.OutOrStdout(), evalReduceExampleYAML)
		return nil
	}
	if opts.validateOnly {
		return validateEvalReduceScenarioSet(cmd, opts.scenarioSetPath, opts.runsDir)
	}
	if opts.repeats < 1 {
		return errfmt.Errorf("--repeats must be >= 1 (got %d)", opts.repeats)
	}
	if strings.TrimSpace(opts.skillFlag) == "" {
		return errfmt.Errorf("--skill is required")
	}
	cmd.SilenceUsage = true
	set, _, err := loadEvalScenarioSet(cmd, opts.scenarioSetPath)
	if err != nil {
		return err
	}
	projectRoot := resolveOptionalProjectRoot(cmd)
	skillID, originalText, detectedImported, err := loadSkillForReduction(cmd, projectRoot, opts.skillFlag)
	if err != nil {
		return err
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())

	// Pure baseline probe mode (--baseline-probe without --candidate-file) reports baseline vs with_skill
	// and size/effect without mutating or reducing the skill.
	if opts.baselineProbeOnly && strings.TrimSpace(opts.candidateFile) == "" {
		return runBaselineProbeMode(ctx, cmd.OutOrStdout(), opts, skillID, originalText, set)
	}

	return runSkillReductionMode(ctx, cmd, opts, projectRoot, skillID, originalText, opts.importedFlag || detectedImported, set)
}

func validateEvalReduceScenarioSet(cmd *cobra.Command, scenarioSetPath, runsDir string) error {
	set, _, err := loadEvalScenarioSet(cmd, scenarioSetPath)
	if err != nil {
		return err
	}
	if valErr := eval.ValidateScenarioSet(set, runsDir); valErr != nil {
		return valErr
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Scenario set %q is valid (%d scenario(s), %d inline rubric(s)).\n", set.ID, len(set.Scenarios), len(set.Rubrics))
	return nil
}

func runBaselineProbeMode(ctx context.Context, out io.Writer, opts evalReduceOptions, skillID, originalText string, set *eval.EvalScenarioSet) error {
	if opts.repeats > 1 {
		return errfmt.Errorf("--baseline-probe grades a single run per arm and cannot be combined with --repeats %d (omit --repeats or set --repeats 1)", opts.repeats)
	}
	probe, err := eval.RunBaselineProbe(ctx, skillID, originalText, set, strings.TrimSpace(opts.runsDir), nil)
	if err != nil {
		return err
	}
	return renderBaselineProbeReport(out, opts.formatFlag, probe)
}

func runSkillReductionMode(ctx context.Context, cmd *cobra.Command, opts evalReduceOptions, projectRoot, skillID, originalText string, isImported bool, set *eval.EvalScenarioSet) error {
	saveSnapshot := opts.saveSnapshot
	if projectRoot == "" {
		if cmd.Flags().Changed("save-snapshot") && saveSnapshot {
			return errfmt.Errorf("--save-snapshot requires a zqk project root (no .zqk directory found); pass --save-snapshot=false to evaluate without saving a snapshot")
		}
		saveSnapshot = false
	}

	var candidateText string
	if strings.TrimSpace(opts.candidateFile) != "" {
		data, readErr := fileutil.ReadFile(opts.candidateFile)
		if readErr != nil {
			return errfmt.Errorf("failed to read --candidate-file %s: %w", opts.candidateFile, readErr)
		}
		candidateText = string(data)
	}

	result, err := eval.EvaluateSkillReduction(ctx, eval.SkillReductionInput{
		ProjectRoot:      projectRoot,
		SkillID:          skillID,
		OriginalText:     originalText,
		CandidateText:    candidateText,
		Imported:         isImported,
		Force:            opts.forceFlag,
		RequireRunRecord: opts.requireRunRecord,
		ScenarioSet:      set,
		RunsDir:          strings.TrimSpace(opts.runsDir),
		Repeats:          opts.repeats,
		SaveSnapshot:     saveSnapshot,
	})
	if err != nil {
		return err
	}

	if !strings.EqualFold(strings.TrimSpace(opts.formatFlag), "json") {
		for _, w := range result.Warnings {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", w)
		}
	}

	if renderErr := renderReductionReport(cmd.OutOrStdout(), opts.formatFlag, result); renderErr != nil {
		return renderErr
	}
	if strings.TrimSpace(opts.candidateFile) != "" && !result.Accepted {
		return errfmt.Errorf("candidate reduction rejected (%s): %s", result.Recommendation, strings.Join(result.Reasons, "; "))
	}
	return nil
}

func splitCSVTargets(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func buildParityObjectSpec(cmd *cobra.Command, root, target, originalDir, preparedOverride string) (eval.ParityObjectSpec, error) {
	spec := eval.ParityObjectSpec{
		ObjectID:            target,
		ObjectKind:          objects.KindAgentSkill,
		PreparedContextText: preparedOverride,
	}
	if strings.HasPrefix(strings.ToUpper(target), "PER-") {
		spec.ObjectKind = objects.KindPersona
	}

	// Check if originalDir points to a single file or directory containing the target markdown file.
	if strings.TrimSpace(originalDir) != "" {
		spec.SearchDirs = []string{originalDir}
		if info, err := fileutil.Stat(originalDir); err == nil {
			if !info.IsDir() {
				spec.OriginalEntryPath = originalDir
			} else {
				for _, cand := range []string{
					filepath.Join(originalDir, target+".md"),
					filepath.Join(originalDir, strings.ToLower(target)+".md"),
					filepath.Join(originalDir, target, "SKILL.md"),
					filepath.Join(originalDir, "SKILL.md"),
				} {
					if fi, sErr := fileutil.Stat(cand); sErr == nil && !fi.IsDir() {
						spec.OriginalEntryPath = cand
						break
					}
				}
			}
		}
	}

	// If target itself is a readable file path, use it as the original entry path when none was resolved.
	if spec.OriginalEntryPath == "" {
		if info, err := fileutil.Stat(target); err == nil && !info.IsDir() {
			spec.OriginalEntryPath = target
			spec.ObjectID = strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
		}
	}

	// Attempt to hydrate Arm B kernel text from storage if not overridden by --prepared-context-file.
	foundInStorage := false
	if st := existingStorageProvider(cmd, root); st != nil {
		ctx := concurrency.ContextOrBackground(cmd.Context())
		secCtx := pkgctx.GetSecurityContext(ctx)
		if secCtx == nil {
			secCtx = pkgctx.NewSecurityContext(pkgctx.SystemAccountID, []string{"system"}, []string{"*"})
		}
		if obj, err := st.Read(ctx, secCtx, target); err == nil && obj != nil {
			foundInStorage = true
			if kind := objects.GetString(obj, objects.FieldKeyKind); strings.TrimSpace(kind) != "" {
				spec.ObjectKind = kind
			}
			if spec.PreparedContextText == "" {
				if instr := objects.GetString(obj, objects.FieldKeyInstructions); strings.TrimSpace(instr) != "" {
					spec.PreparedContextText = instr
				} else if desc := objects.GetString(obj, objects.FieldKeyDescription); strings.TrimSpace(desc) != "" {
					spec.PreparedContextText = desc
				}
			}
		}
	}

	if !foundInStorage && spec.OriginalEntryPath == "" {
		return eval.ParityObjectSpec{}, errfmt.Errorf("parity target %q not found as a kernel object or file", target)
	}
	return spec, nil
}

func loadSkillForReduction(cmd *cobra.Command, root, skillRef string) (string, string, bool, error) {
	trimmed := strings.TrimSpace(skillRef)
	// 1. Direct file or skill directory containing SKILL.md on disk.
	if info, err := fileutil.Stat(trimmed); err == nil {
		targetFile := trimmed
		if info.IsDir() {
			targetFile = filepath.Join(trimmed, "SKILL.md")
		}
		if fi, fErr := fileutil.Stat(targetFile); fErr == nil && !fi.IsDir() {
			data, readErr := fileutil.ReadFile(targetFile)
			if readErr != nil {
				return "", "", false, errfmt.Errorf("failed to read skill file %s: %w", targetFile, readErr)
			}
			id := strings.TrimSuffix(filepath.Base(targetFile), filepath.Ext(targetFile))
			if strings.EqualFold(id, "SKILL") {
				id = filepath.Base(filepath.Dir(targetFile))
			}
			return id, string(data), false, nil
		}
	}

	// 2. Kernel object from storage.
	if st := existingStorageProvider(cmd, root); st != nil {
		ctx := concurrency.ContextOrBackground(cmd.Context())
		secCtx := pkgctx.GetSecurityContext(ctx)
		if secCtx == nil {
			secCtx = pkgctx.NewSecurityContext(pkgctx.SystemAccountID, []string{"system"}, []string{"*"})
		}
		obj, err := st.Read(ctx, secCtx, trimmed)
		if err != nil {
			return "", "", false, errfmt.Errorf("failed to load skill %s from storage: %w", trimmed, err)
		}
		if obj == nil {
			return "", "", false, errfmt.Errorf("skill %s not found", trimmed)
		}
		instr, _ := obj[objects.FieldKeyInstructions].(string)
		if strings.TrimSpace(instr) == "" {
			instr, _ = obj[objects.FieldKeyDescription].(string)
		}
		if strings.TrimSpace(instr) == "" {
			return "", "", false, errfmt.Errorf("skill %s does not contain instructions", trimmed)
		}
		imported := isObjectMarkedImported(obj)
		return trimmed, instr, imported, nil
	}

	return "", "", false, errfmt.Errorf("skill %s not found as a file or kernel object", trimmed)
}

func isObjectMarkedImported(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	if v, ok := obj["imported"].(bool); ok && v {
		return true
	}
	for _, key := range []string{"source_path", "imported_from", "origin_path"} {
		if strings.TrimSpace(objects.GetString(obj, key)) != "" {
			return true
		}
	}
	return false
}

func renderParityReport(out io.Writer, formatFlag string, report *eval.ParityEvalReport) error {
	switch strings.ToLower(strings.TrimSpace(formatFlag)) {
	case "json":
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	case "yaml", "yml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		fmt.Fprint(out, string(data))
		return nil
	default:
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintln(out, "  Import Parity Evaluation (original_prompt vs kernel_graph)")
		fmt.Fprintln(out, "================================================================================")
		for _, r := range report.Results {
			fmt.Fprintf(out, "Object: %s (%s)\n", r.ObjectID, r.ObjectKind)
			fmt.Fprintf(out, "  Verdict       : %s (parity_shown=%v)\n", r.Verdict, r.ParityShown)
			fmt.Fprintf(out, "  Pass Rates    : original=%.2f (crit_fail=%d) | kernel=%.2f (crit_fail=%d) | samples=%d\n",
				r.OriginalPassRate, r.OriginalCriticalFailures, r.KernelPassRate, r.KernelCriticalFailures, r.SampleSize)
			fmt.Fprintf(out, "  Delivery Diff : %s (orig=%dw/%dtok, kernel=%dw/%dtok)\n",
				r.DeliveryDiff.Summary, r.DeliveryDiff.OriginalWords, r.DeliveryDiff.OriginalTokens,
				r.DeliveryDiff.KernelWords, r.DeliveryDiff.KernelTokens)
			for _, d := range r.DifferingItems {
				fmt.Fprintf(out, "  Item Diff     : %s/%s (critical=%v) orig=%.2f -> kernel=%.2f (delta=%+.2f)\n",
					d.ScenarioID, d.ItemID, d.Critical, d.OriginalPassRate, d.KernelPassRate, d.Delta)
			}
			for _, note := range r.CauseNotes {
				fmt.Fprintf(out, "  Cause Note    : %s\n", note)
			}
			fmt.Fprintln(out)
		}
		return nil
	}
}

func renderBaselineProbeReport(out io.Writer, formatFlag string, report *eval.BaselineProbeReport) error {
	switch strings.ToLower(strings.TrimSpace(formatFlag)) {
	case "json":
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	case "yaml", "yml":
		data, err := yaml.Marshal(report)
		if err != nil {
			return err
		}
		fmt.Fprint(out, string(data))
		return nil
	default:
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "  Skill Baseline Probe: %s\n", report.SkillID)
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "Baseline Pass Rate   : %.2f\n", report.BaselinePassRate)
		fmt.Fprintf(out, "With-Skill Pass Rate : %.2f\n", report.WithSkillPassRate)
		fmt.Fprintf(out, "Size & Effect        : %d words (~%d tokens), %d item(s) moved\n",
			report.SizeEffect.Words, report.SizeEffect.EstimatedTokens, report.SizeEffect.ItemsMovedCount)
		fmt.Fprintf(out, "Recommendation       : %s\n", report.Recommendation)
		if report.RemovalOrContractCandidate {
			fmt.Fprintln(out, "  [!] Moves 0 rubric items over baseline — candidate for removal or reduction to a short output contract.")
		}
		for _, m := range report.MovedItems {
			fmt.Fprintf(out, "  + Moved     : %s/%s (critical=%v) %.2f -> %.2f (%+.2f)\n",
				m.ScenarioID, m.ItemID, m.Critical, m.BaselinePassRate, m.WithSkillPassRate, m.Delta)
		}
		for _, r := range report.RegressedItems {
			fmt.Fprintf(out, "  - Regressed : %s/%s (critical=%v) %.2f -> %.2f (%+.2f)\n",
				r.ScenarioID, r.ItemID, r.Critical, r.BaselinePassRate, r.WithSkillPassRate, r.Delta)
		}
		return nil
	}
}

func renderReductionReport(out io.Writer, formatFlag string, res *eval.SkillReductionResult) error {
	switch strings.ToLower(strings.TrimSpace(formatFlag)) {
	case "json":
		data, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(data))
		return nil
	case "yaml", "yml":
		data, err := yaml.Marshal(res)
		if err != nil {
			return err
		}
		fmt.Fprint(out, string(data))
		return nil
	default:
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "  Skill Reduction Evaluation: %s\n", res.SkillID)
		fmt.Fprintln(out, "================================================================================")
		fmt.Fprintf(out, "Accepted        : %v (%s)\n", res.Accepted, res.Recommendation)
		fmt.Fprintf(out, "Size Delta      : %d -> %d words (saved %d words, ~%d tokens)\n",
			res.OriginalWords, res.CandidateWords, res.WordsSaved, res.TokensSaved)
		fmt.Fprintf(out, "Held-Out Rate   : original=%.2f -> candidate=%.2f (critical failures=%d, held-out scenarios=%d)\n",
			res.OriginalHeldOutPassRate, res.CandidateHeldOutRate, res.CandidateCriticalFails, res.HeldOutScenariosCount)
		fmt.Fprintf(out, "Size & Effect   : %d words (~%d tokens), %d item(s) moved, costly_low_effect=%v\n",
			res.SizeEffect.Words, res.SizeEffect.EstimatedTokens, res.SizeEffect.ItemsMovedCount, res.SizeEffect.CostlyLowEffect)
		if res.Ambiguity != nil {
			fmt.Fprintf(out, "Ambiguity Check : flagged=%v (orig_disagree=%.3f, cand_disagree=%.3f, repeats=%d)\n",
				res.Ambiguity.AmbiguityFlagged, res.Ambiguity.OriginalDisagreement, res.Ambiguity.CandidateDisagreement, res.Ambiguity.RepeatsEvaluated)
		}
		if res.PreservedSnapshot != nil {
			fmt.Fprintf(out, "Snapshot Saved  : %s (%s)\n", res.PreservedSnapshot.SnapshotID, res.PreservedSnapshot.RecoverablePath)
		}
		for _, reason := range res.Reasons {
			fmt.Fprintf(out, "  • %s\n", reason)
		}
		return nil
	}
}

const evalReduceExampleYAML = `schema_version: 1
id: SET-EXAMPLE-001
title: Minimal Skill Reduction Scenario Set
scenarios:
  - id: SCN-001
    title: Review Output Check
    task: Write review.md summarizing findings.
    held_out: true
    rubric_id: RUBRIC-EXAMPLE
rubrics:
  - id: RUBRIC-EXAMPLE
    title: Minimal Example Rubric
    items:
      - id: item-finding-present
        description: Output includes a Finding marker
        critical: true
        check_type: text_present
        target: review.md
        pattern: "Finding:"
# --runs-dir layout (optional pre-executed arm folders):
#   <runs-dir>/<skill-id>/<arm>/<scenario-id>/  (or <runs-dir>/<arm>/<scenario-id>/)
#   arms: baseline | skill_text | candidate_reduced
#   with --repeats >= 2: .../run-1/, .../run-2/, ...
`

// loadEvalScenarioSet validates and loads the scenario set requested by an eval command.
func loadEvalScenarioSet(cmd *cobra.Command, scenarioSetPath string) (*eval.EvalScenarioSet, string, error) {
	if strings.TrimSpace(scenarioSetPath) == "" {
		return nil, "", errfmt.Errorf("--scenario-set is required")
	}
	set, err := eval.LoadScenarioSet(scenarioSetPath)
	if err != nil {
		return nil, "", err
	}
	return set, resolveRoot(cmd), nil
}
