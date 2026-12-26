package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentdelivery"
	"github.com/zqk-os/zqk/pkg/agentprompt"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/entitlements"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/evolution"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/locknames"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

// EvolveOptions holds the execution options for evolve
type EvolveOptions struct {
	MaxComplexity int
	Limit         int
	DryRun        bool
	OutputPath    string
	SystemsOnly   bool
	BrandOnly     bool
	Autonomous    bool
}

// EvolutionCandidate represents a target for recursive improvement
type EvolutionCandidate struct {
	ID         string
	Name       string
	Kind       string
	Location   string
	Complexity int
	Reason     string
	Context    string
}

// NewEvolveCmd creates the system evolve command
func NewEvolveCmd() *cobra.Command {
	opts := &EvolveOptions{}
	cmd := bldr_cli_cmd_v1.NewSystemEvolveCommandBuilder()

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		// Map builder-managed flags back to options struct
		var flags clipkg.FlagBag
		opts.MaxComplexity = flags.Int(cmd, "max-complexity")
		opts.Limit = flags.Int(cmd, "limit")
		opts.DryRun = flags.Bool(cmd, "dry-run")
		opts.SystemsOnly = flags.Bool(cmd, "systems-only")
		opts.BrandOnly = flags.Bool(cmd, "brand-only")
		opts.Autonomous = flags.Bool(cmd, "autonomous")
		opts.OutputPath = flags.String(cmd, "output-path")
		if err := flags.Err(); err != nil {
			return err
		}

		return runEvolve(cmd, opts)
	}

	return cmd
}

type evolveSkillSections struct {
	ast   string
	arch  string
	brand string
}

func writeEvolveOutput(cmd *cobra.Command, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if err := cli.WriteOutput(cmd, []byte(msg)); err != nil {
		logging.LogSwallowedError(err)
	}
}

func runEvolve(cmd *cobra.Command, opts *EvolveOptions) error {
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		return err
	}
	ctx := proc.OperationContext()
	sp := proc.Storage()
	secCtx := proc.SecurityContext()

	if opts.Limit <= 0 {
		return errfmt.Errorf("--limit must be greater than 0 (got %d)", opts.Limit)
	}
	if opts.MaxComplexity < 0 {
		return errfmt.Errorf("--max-complexity must be >= 0 (got %d)", opts.MaxComplexity)
	}

	if err := entitlements.CheckEvolveEntitlement(ctx, opts.Limit); err != nil {
		return cli.Guard(cmd).Err(err).Return()
	}

	candidates := collectEvolveCandidates(ctx, cmd, proc, opts)
	if len(candidates) == 0 {
		writeEvolveOutput(cmd, "No evolution candidates found. The kernel is in a state of high structural integrity.\n")
		return nil
	}

	writeEvolveOutput(cmd, "Found %d total evolution candidates. Selection limit: %d.\n\n", len(candidates), opts.Limit)
	if len(candidates) > opts.Limit {
		candidates = candidates[:opts.Limit]
	}

	for _, c := range candidates {
		writeEvolveOutput(cmd, "📍 Candidate: %s (%s)\n   Reason: %s\n\n", c.Name, c.Kind, c.Reason)
	}

	if opts.DryRun {
		writeEvolveOutput(cmd, "Dry run complete. No agents dispatched.\n")
		return nil
	}

	var mu sync.Mutex
	evolutionHandoffDir, err := dispatchEvolveHealingCycle(ctx, cmd, proc, opts, candidates, &mu)
	if err != nil {
		return err
	}

	recordEvolutionCycle(ctx, sp, secCtx, opts.MaxComplexity, len(candidates))
	reportEvolutionCompletion(ctx, cmd, &mu, proc, opts, len(candidates), evolutionHandoffDir)
	return nil
}

func collectEvolveCandidates(ctx context.Context, cmd *cobra.Command, proc *cli.Processor, opts *EvolveOptions) []EvolutionCandidate {
	var candidates []EvolutionCandidate
	projectRoot := proc.ProjectRoot()

	if opts.BrandOnly || !opts.SystemsOnly {
		candidates = append(candidates, scanBrandingDriftCandidates(ctx, cmd, projectRoot)...)
	}
	if opts.SystemsOnly || !opts.BrandOnly {
		candidates = append(candidates, scanSystemDriftCandidates(ctx, cmd, proc)...)
	}
	if !opts.SystemsOnly && !opts.BrandOnly {
		candidates = append(candidates, scanASTComplexityCandidates(ctx, cmd, projectRoot, opts.MaxComplexity)...)
	}
	return candidates
}

func scanBrandingDriftCandidates(ctx context.Context, cmd *cobra.Command, projectRoot string) []EvolutionCandidate {
	writeEvolveOutput(cmd, "Scanning for legacy branding references (nexus-os, nexos, workstream-os)...\n")

	legacyPatterns := []string{"nexus-os", "nexos", "NexOS", "nex-os", "workstream-os"}
	patternStr := strings.Join(legacyPatterns, "|")

	grepCmd := execwrap.CommandContext(ctx, "grep", "-rEil", patternStr, ".")
	grepCmd.Dir = projectRoot
	output, grepErr := grepCmd.CombinedOutput()
	if grepErr != nil && len(output) == 0 {
		logging.LogSwallowedError(grepErr)
	}

	var candidates []EvolutionCandidate
	for _, file := range strings.Split(string(output), "\n") {
		f := strings.TrimSpace(file)
		if f == "" || strings.HasPrefix(f, ".git/") || strings.HasPrefix(f, "bin/") || strings.Contains(f, filepath.Join(paths.ProjectDataDir, paths.CacheDir)) {
			continue
		}
		candidates = append(candidates, EvolutionCandidate{
			Name:     filepath.Base(f),
			Kind:     "file_branding",
			Location: f,
			Reason:   "Legacy branding reference detected",
		})
	}
	// grep returns matches in directory traversal order, which differs across
	// filesystems. Sort branding candidates by the name shown in the output,
	// with the location as a tie-breaker, so a selection limit chooses the
	// same files on every platform.
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Name != candidates[j].Name {
			return candidates[i].Name < candidates[j].Name
		}
		return candidates[i].Location < candidates[j].Location
	})
	return candidates
}

func scanSystemDriftCandidates(ctx context.Context, cmd *cobra.Command, proc *cli.Processor) []EvolutionCandidate {
	writeEvolveOutput(cmd, "Analyzing system objects for environment drift and stale paths...\n")

	jobFilter := storage.ListFilter{Kind: objects.KindSchedulerJob, Limit: 0}
	jobs, err := proc.Storage().List(ctx, proc.SecurityContext(), proc.StorageContext(), jobFilter)
	if err != nil {
		return nil
	}

	projectRoot := proc.ProjectRoot()
	var candidates []EvolutionCandidate
	for _, job := range jobs.Objects {
		id := objects.GetString(job, objects.FieldKeyID)
		title := objects.GetString(job, objects.FieldKeyTitle)
		workingDir := objects.GetString(job, objects.FieldKeyWorkingDirectory)

		if workingDir != "" && workingDir != projectRoot && !strings.HasPrefix(workingDir, projectRoot) {
			candidates = append(candidates, EvolutionCandidate{
				ID:     id,
				Name:   title,
				Kind:   objects.KindSchedulerJob,
				Reason: fmt.Sprintf("Stale working directory: %s (Project Root: %s)", workingDir, projectRoot),
			})
		}
	}
	return candidates
}

func scanASTComplexityCandidates(ctx context.Context, cmd *cobra.Command, projectRoot string, maxComplexity int) []EvolutionCandidate {
	writeEvolveOutput(cmd, "Scanning codebase for AST entities with complexity > %d...\n", maxComplexity)
	ext := observer.GoExtractor{}
	extractResult, err := observer.ExtractFromDir(ctx, nil, projectRoot, []observer.Extractor{ext})
	if err != nil {
		writeEvolveOutput(cmd, "Warning: AST scan failed: %v\n", err)
		return nil
	}

	var candidates []EvolutionCandidate
	for _, ent := range extractResult.Entities {
		if ent.Complexity > maxComplexity {
			candidates = append(candidates, EvolutionCandidate{
				Name:       ent.Name,
				Kind:       ent.Kind,
				Location:   fmt.Sprintf("%s:%d", ent.File, ent.Line),
				Complexity: ent.Complexity,
				Reason:     fmt.Sprintf("High cyclomatic complexity (%d > %d)", ent.Complexity, maxComplexity),
				Context:    ent.Signature,
			})
		}
	}
	return candidates
}

func loadSkillSectionOrEmpty(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, query string) string {
	skill, err := agentprompt.LoadRelevantSkills(ctx, sp, secCtx, query)
	if err != nil {
		logging.LogSwallowedError(err)
		return ""
	}
	if skill == nil {
		return ""
	}
	return skill.GeneratePromptSection()
}

func dispatchEvolveHealingCycle(ctx context.Context, cmd *cobra.Command, proc *cli.Processor, opts *EvolveOptions, candidates []EvolutionCandidate, mu *sync.Mutex) (string, error) {
	projectRoot := proc.ProjectRoot()
	sp := proc.Storage()
	secCtx := proc.SecurityContext()

	evolutionHandoffDir := opts.OutputPath
	if evolutionHandoffDir == "" {
		evolutionHandoffDir = filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, "evolution")
	}

	policyEnforcement, err := agentprompt.LoadActivePolicies(ctx, sp, secCtx)
	if err != nil {
		return "", errfmt.Newf("failed to load policies for evolution cycle").Wrap(err)
	}
	policySection := policyEnforcement.GeneratePromptSection()

	skills := evolveSkillSections{
		ast:   loadSkillSectionOrEmpty(ctx, sp, secCtx, "Go AST Expert Refactoring"),
		arch:  loadSkillSectionOrEmpty(ctx, sp, secCtx, "System Architect Healing"),
		brand: loadSkillSectionOrEmpty(ctx, sp, secCtx, "Brand Specialist Cleanup"),
	}

	lockLogger := logging.GetLockLoggerFromProfile(proc.Context().Profile)
	pool := goroutinelabels.NewPool(goroutinelabels.DefaultBudget(), "evolution_engine", "performing autonomous healing", len(candidates), len(candidates))
	pool.Start(ctx)

	for _, cand := range candidates {
		cand := cand
		if submitErr := pool.Submit(ctx, func(workerCtx context.Context) error {
			if lockErr := concurrency.RunInLockWithLogger(mu, locknames.LockNameEvolutionOutput, lockLogger, func() error {
				writeEvolveOutput(cmd, "🚀 Evolving: %s (%s)...\n", cand.Name, cand.Kind)
				return nil
			}); lockErr != nil {
				logging.LogSwallowedError(lockErr)
			}

			promptMarkdown := buildEvolutionPrompt(cand, projectRoot, policySection, opts.MaxComplexity, skills)
			prompt := agentdelivery.Prompt{
				Markdown: []byte(promptMarkdown),
				Format:   "agent-prompt",
				DestPath: filepath.Join(evolutionHandoffDir, fmt.Sprintf("evolve_%s_%s.md", cand.Kind, cand.Name)),
			}

			if err := fileutil.EnsureDir(filepath.Dir(prompt.DestPath)); err != nil {
				return err
			}
			return fileutil.WriteSecureFile(prompt.DestPath, prompt.Markdown)
		}); submitErr != nil {
			logging.LogSwallowedError(submitErr)
		}
	}

	pool.Stop()
	return evolutionHandoffDir, nil
}

func buildEvolutionPrompt(cand EvolutionCandidate, projectRoot, policySection string, maxComplexity int, skills evolveSkillSections) string {
	switch cand.Kind {
	case "file_branding":
		return fmt.Sprintf("# Evolution Context: Branding Cleanup\n"+
			"Target File: `%s` \n"+
			"Defect: %s\n\n"+
			"%s\n%s\n"+
			"## Cleanup Goal\n"+
			"- Replace all legacy project names (nexus-os, nexos, workstream-os) with the current brand: **ZQK (Zen Quantum Kernel)**.\n"+
			"- Prefer using brand-aware abstractions (e.g. from `pkg/brand` if in code) to enable future white-labeling.\n"+
			"- Ensure all internal documentation and tool references are consistent.\n",
			cand.Location, cand.Reason, policySection, skills.brand)
	case objects.KindSchedulerJob:
		return fmt.Sprintf("# Evolution Context: System Object Healing\n"+
			"Target Object: %s (%s)\n"+
			"ID: %s\n"+
			"Defect: %s\n\n"+
			"%s\n%s\n"+
			"## Healing Goal\n"+
			"- Update the scheduler_job object to align with the current project root: `%s`.\n"+
			"- Repair any stale paths in metadata (logs, fingerprints).\n"+
			"- Ensure the job is enabled and ready for execution in the current environment.\n",
			cand.Name, cand.Kind, cand.ID, cand.Reason, policySection, skills.arch, projectRoot)
	default:
		return fmt.Sprintf("# Evolution Context: Autonomous Refactoring\n"+
			"Target Entity: %s (%s)\n"+
			"Location: `%s` \n"+
			"Defect: %s\n\n"+
			"%s\n%s\n"+
			"## Refactoring Goal\n"+
			"- Reduce the cyclomatic complexity below %d.\n"+
			"- Maintain strict structural integrity using AST-based manipulation.\n"+
			"- Follow the 'Mandatory AST-Based Go Refactoring' policy.\n",
			cand.Name, cand.Kind, cand.Location, cand.Reason, policySection, skills.ast, maxComplexity)
	}
}

func recordEvolutionCycle(ctx context.Context, sp storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, maxComplexity, candidateCount int) {
	evolutionEntry := map[string]any{
		objects.FieldKeyID:                  fmt.Sprintf("EVOL-%d", time.Now().Unix()),
		objects.FieldKeyKind:                objects.KindEvolutionManagement,
		objects.FieldKeyTitle:               fmt.Sprintf("Evolution Cycle: %s", zqktime.NowRFC3339UTC()),
		objects.FieldKeyStrategy:            "adaptive",
		objects.FieldKeyPeriod:              time.Now().UTC().Format("2006-01-02"),
		objects.FieldKeyDescription:         fmt.Sprintf("Autonomous healing cycle targeting complexity > %d. Processed %d candidates.", maxComplexity, candidateCount),
		objects.FieldKeyAdaptiveAdjustments: []string{fmt.Sprintf("Processed %d candidates", candidateCount)},
		// complete, not implemented: the evolution_management lifecycle is
		// planning/active/complete/archived/error. "implemented" belongs to other kinds, so every
		// cycle record written here was rejected — silently, because the error is discarded.
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}
	if err := sp.Create(ctx, secCtx, evolutionEntry); err != nil {
		logging.LogSwallowedError(err)
	}
}

func reportEvolutionCompletion(ctx context.Context, cmd *cobra.Command, mu *sync.Mutex, proc *cli.Processor, opts *EvolveOptions, candidateCount int, handoffDir string) {
	lockLogger := logging.GetLockLoggerFromProfile(proc.Context().Profile)
	if lockErr := concurrency.RunInLockWithLogger(mu, locknames.LockNameEvolutionOutput, lockLogger, func() error {
		writeEvolveOutput(cmd, "\nEvolution cycle complete.\n")
		writeEvolveOutput(cmd, "  - Candidates processed: %d\n", candidateCount)
		writeEvolveOutput(cmd, "  - Prompts delivered to: %s\n", handoffDir)
		writeEvolveOutput(cmd, "  - Next step: specialized sub-agents (Coder, System Architect, Brand Specialist) should process the evolution log.\n")

		if opts.Autonomous {
			runAutonomousSkillRecombination(ctx, cmd)
		}
		return nil
	}); lockErr != nil {
		logging.LogSwallowedError(lockErr)
	}
}

func runAutonomousSkillRecombination(ctx context.Context, cmd *cobra.Command) {
	writeEvolveOutput(cmd, "\n[AUTONOMOUS] Autonomous evolution active. Triggering skill recombination...\n")
	composer := evolution.NewAutonomousSkillComposer()

	// Placeholder skill A and B for testing the composer invocation
	skillA := map[string]any{
		objects.FieldKeyKind:         "skill",
		objects.FieldKeyName:         "System Architect Healing",
		objects.FieldKeyDescription:  "Heals system objects.",
		objects.FieldKeyInstructions: "Fix stale paths and structural issues.",
	}
	skillB := map[string]any{
		objects.FieldKeyKind:         "skill",
		objects.FieldKeyName:         "Brand Specialist Cleanup",
		objects.FieldKeyDescription:  "Cleans up legacy branding.",
		objects.FieldKeyInstructions: "Remove old brand names.",
	}

	recombined, err := composer.Recombine(ctx, skillA, skillB)
	if err != nil {
		writeEvolveOutput(cmd, "[AUTONOMOUS] Skill recombination failed: %v\n", err)
		return
	}
	writeEvolveOutput(cmd, "[AUTONOMOUS] Successfully recombined into new skill: %s\n", recombined[objects.FieldKeyName])
	// In a full implementation, we would save this back to the object store
}
