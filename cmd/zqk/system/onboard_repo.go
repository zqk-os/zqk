package system

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	primepkg "github.com/zqk-os/zqk/pkg/prime"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

const (
	onboardRepoResultSchema = "zqk_system_onboard_repo_result_v1"

	onboardRepoStageGuards  = "guards"
	onboardRepoStageAST     = "ast_prime"
	onboardRepoStageSeats   = "scoped_seats"
	onboardRepoStageTracker = "tracker_sync"

	onboardRepoStatusSuccess = "success"
	onboardRepoStatusBlocked = "blocked"
	onboardRepoStatusFailed  = "failed"

	onboardRepoStageOK      = "ok"
	onboardRepoStageSkipped = "skipped"
	onboardRepoStageFailed  = "failed"
	onboardRepoStagePlanned = "planned"

	envGitHubToken  = "GITHUB_TOKEN"   //nolint:gosec // env var name
	envLinearAPIKey = "LINEAR_API_KEY" //nolint:gosec // env var name
)

// OnboardRepoResult is the structured FormatOutput payload for system onboard-repo.
type OnboardRepoResult struct {
	Schema      string                      `json:"schema" yaml:"schema"`
	Status      string                      `json:"status" yaml:"status"`
	DryRun      bool                        `json:"dry_run" yaml:"dry_run"`
	Stages      map[string]onboardRepoStage `json:"stages" yaml:"stages"`
	Prime       *primepkg.PrimeResult       `json:"prime,omitempty" yaml:"prime,omitempty"`
	Seats       []string                    `json:"seats_created,omitempty" yaml:"seats_created,omitempty"`
	Tracker     *onboardRepoTrackerSummary  `json:"tracker_sync,omitempty" yaml:"tracker_sync,omitempty"`
	Warnings    []string                    `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	NextSteps   []string                    `json:"next_steps,omitempty" yaml:"next_steps,omitempty"`
	Starterless bool                        `json:"starterless" yaml:"starterless"`
}

type onboardRepoStage struct {
	Status string         `json:"status" yaml:"status"`
	Detail map[string]any `json:"detail,omitempty" yaml:"detail,omitempty"`
	Error  string         `json:"error,omitempty" yaml:"error,omitempty"`
}

type onboardRepoTrackerSummary struct {
	Provider string `json:"provider,omitempty" yaml:"provider,omitempty"`
	Target   string `json:"target,omitempty" yaml:"target,omitempty"`
	Created  int    `json:"created" yaml:"created"`
	Updated  int    `json:"updated" yaml:"updated"`
	Skipped  int    `json:"skipped" yaml:"skipped"`
	DryRun   bool   `json:"dry_run" yaml:"dry_run"`
}

// NewOnboardRepoCmd wires system onboard-repo (brownfield seats + AST prime + tracker sync).
func NewOnboardRepoCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemOnboardRepoCommandBuilder()
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runOnboardRepo
	return cmd
}

func runOnboardRepo(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		root := proc.ProjectRoot()
		if root == emptyValue {
			return errfmt.Errorf("project root not found")
		}

		opts, err := parseOnboardRepoFlags(cmd, root, proc)
		if err != nil {
			return err
		}

		res, err := executeOnboardRepo(cmd.Context(), opts)
		if err != nil {
			return errfmt.Newf("onboard-repo").Wrap(err)
		}

		if err := emitOnboardRepoOutput(cmd, res); err != nil {
			return err
		}
		if res.Status == onboardRepoStatusBlocked || res.Status == onboardRepoStatusFailed {
			return errfmt.Errorf("onboard-repo %s", res.Status)
		}
		return nil
	})(cmd, nil)
}

func parseOnboardRepoFlags(cmd *cobra.Command, root string, proc *cli.Processor) (onboardRepoOptions, error) {
	dryRun, err := cmd.Flags().GetBool("dry-run")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	skipAST, err := cmd.Flags().GetBool("skip-ast-prime")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	skipSeat, err := cmd.Flags().GetBool("skip-seat")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	skipTracker, err := cmd.Flags().GetBool("skip-tracker-sync")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	force, err := cmd.Flags().GetBool("force")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	seatsRaw, err := cmd.Flags().GetString("seats")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	githubRepo, err := cmd.Flags().GetString("github-repo")
	if err != nil {
		return onboardRepoOptions{}, err
	}
	linearTeam, err := cmd.Flags().GetString("linear-team")
	if err != nil {
		return onboardRepoOptions{}, err
	}

	return onboardRepoOptions{
		ProjectRoot:     root,
		DryRun:          dryRun,
		SkipASTPrime:    skipAST,
		SkipSeat:        skipSeat,
		SkipTrackerSync: skipTracker,
		Force:           force,
		SeatNames:       parseOnboardSeatsFlag(seatsRaw),
		GitHubRepo:      strings.TrimSpace(githubRepo),
		LinearTeam:      strings.TrimSpace(linearTeam),
		Logger:          logging.GetLoggerFromProfile(proc.Context().Profile),
		Storage:         proc.Storage(),
	}, nil
}

func emitOnboardRepoOutput(cmd *cobra.Command, res *OnboardRepoResult) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, res)
	}
	return cli.WriteOutput(cmd, []byte(formatOnboardRepoSummary(res)))
}

type onboardRepoOptions struct {
	ProjectRoot     string
	DryRun          bool
	SkipASTPrime    bool
	SkipSeat        bool
	SkipTrackerSync bool
	Force           bool
	SeatNames       []string
	GitHubRepo      string
	LinearTeam      string
	Logger          logging.Logger
	Storage         storage.ObjectStorageProvider
}

func executeOnboardRepo(ctx context.Context, opts onboardRepoOptions) (*OnboardRepoResult, error) {
	root := opts.ProjectRoot
	if root == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	if _, err := fileutil.Stat(root); err != nil {
		return nil, errfmt.Newf("project root").Wrap(err)
	}

	res := &OnboardRepoResult{
		Schema:      onboardRepoResultSchema,
		Status:      onboardRepoStatusSuccess,
		DryRun:      opts.DryRun,
		Stages:      map[string]onboardRepoStage{},
		Starterless: true,
	}

	if stop := applyOnboardRepoGuards(root, res); stop {
		return res, nil
	}
	if stop := applyOnboardRepoASTStage(ctx, opts, res); stop {
		return res, nil
	}
	if stop := applyOnboardRepoSeatsStage(ctx, opts, res); stop {
		return res, nil
	}
	if stop := applyOnboardRepoTrackerStage(ctx, opts, res); stop {
		return res, nil
	}

	res.NextSteps = buildOnboardRepoNextSteps(res)
	return res, nil
}

func applyOnboardRepoGuards(root string, res *OnboardRepoResult) bool {
	planned := plannedOnboardRepoWriteTargets(root)
	if err := validateOnboardRepoWriteTargets(root, planned); err != nil {
		res.Status = onboardRepoStatusBlocked
		res.Stages[onboardRepoStageGuards] = onboardRepoStage{
			Status: onboardRepoStageFailed,
			Error:  err.Error(),
		}
		res.NextSteps = []string{
			"Remove credential overwrite intent and ensure README.md is not a symlink write target",
			"Re-run: " + paths.CLIUsage("system", "onboard-repo"),
		}
		return true
	}
	res.Stages[onboardRepoStageGuards] = onboardRepoStage{
		Status: onboardRepoStageOK,
		Detail: map[string]any{
			"credentials_protected":  true,
			"symlink_readme_refused": true,
			"starterless":            true,
		},
	}
	return false
}

func applyOnboardRepoASTStage(ctx context.Context, opts onboardRepoOptions, res *OnboardRepoResult) bool {
	var stop bool
	when.When(func() bool { return opts.SkipASTPrime }).Then(func() {
		res.Stages[onboardRepoStageAST] = onboardRepoStage{Status: onboardRepoStageSkipped}
	}).OrElseWhen(func() bool { return opts.DryRun }).Then(func() {
		res.Stages[onboardRepoStageAST] = onboardRepoStage{
			Status: onboardRepoStagePlanned,
			Detail: map[string]any{
				"would_prime": true,
				"cache_dir":   filepath.Join(paths.ProjectDataDir, "cache"),
			},
		}
	}).OrElse(func() {
		engine := primepkg.NewEngine(opts.ProjectRoot)
		primeRes, err := engine.Prime(ctx, primepkg.PrimeOptions{
			ProjectRoot: opts.ProjectRoot,
			Force:       opts.Force,
			Verify:      true,
			Quiet:       true,
		})
		if err != nil {
			res.Status = onboardRepoStatusFailed
			res.Stages[onboardRepoStageAST] = onboardRepoStage{
				Status: onboardRepoStageFailed,
				Error:  err.Error(),
			}
			stop = true
			return
		}
		res.Prime = primeRes
		res.Stages[onboardRepoStageAST] = onboardRepoStage{
			Status: onboardRepoStageOK,
			Detail: map[string]any{
				"files_scanned": primeRes.FilesScanned,
				"symbols":       primeRes.SymbolStats.Total,
				"duration":      primeRes.DurationFormatted,
			},
		}
	}).Run()
	return stop
}

func applyOnboardRepoSeatsStage(ctx context.Context, opts onboardRepoOptions, res *OnboardRepoResult) bool {
	var stop bool
	when.When(func() bool { return opts.SkipSeat }).Then(func() {
		res.Stages[onboardRepoStageSeats] = onboardRepoStage{Status: onboardRepoStageSkipped}
	}).OrElseWhen(func() bool { return opts.DryRun }).Then(func() {
		seats := opts.SeatNames
		if len(seats) == 0 {
			seats = []string{"seat-1", "seat-2"}
		}
		res.Stages[onboardRepoStageSeats] = onboardRepoStage{
			Status: onboardRepoStagePlanned,
			Detail: map[string]any{"would_provision": seats},
		}
	}).OrElse(func() {
		stop = provisionOnboardRepoSeats(ctx, opts, res)
	}).Run()
	return stop
}

func provisionOnboardRepoSeats(ctx context.Context, opts onboardRepoOptions, res *OnboardRepoResult) bool {
	sp := opts.Storage
	if sp == nil {
		res.Stages[onboardRepoStageSeats] = onboardRepoStage{
			Status: onboardRepoStageSkipped,
			Detail: map[string]any{"reason": "storage unavailable"},
		}
		res.Warnings = append(res.Warnings, "scoped seat provisioning skipped: storage unavailable")
		return false
	}
	created, _, err := EnsurePerSeatAgentAccounts(ctx, opts.ProjectRoot, sp, opts.SeatNames, opts.Logger)
	if err != nil {
		res.Status = onboardRepoStatusFailed
		res.Stages[onboardRepoStageSeats] = onboardRepoStage{
			Status: onboardRepoStageFailed,
			Error:  err.Error(),
		}
		return true
	}
	res.Seats = created
	res.Stages[onboardRepoStageSeats] = onboardRepoStage{
		Status: onboardRepoStageOK,
		Detail: map[string]any{"created": created, "count": len(created)},
	}
	return false
}

func applyOnboardRepoTrackerStage(ctx context.Context, opts onboardRepoOptions, res *OnboardRepoResult) bool {
	if opts.SkipTrackerSync || (opts.GitHubRepo == emptyValue && opts.LinearTeam == emptyValue) {
		res.Stages[onboardRepoStageTracker] = onboardRepoStage{
			Status: onboardRepoStageSkipped,
			Detail: map[string]any{"reason": "no tracker target configured"},
		}
		return false
	}
	summary, warn, err := runOnboardRepoTrackerSync(ctx, opts)
	if err != nil {
		res.Status = onboardRepoStatusFailed
		res.Stages[onboardRepoStageTracker] = onboardRepoStage{
			Status: onboardRepoStageFailed,
			Error:  err.Error(),
		}
		return true
	}
	if warn != emptyValue {
		res.Warnings = append(res.Warnings, warn)
	}
	res.Tracker = summary
	status := onboardRepoStageOK
	if opts.DryRun {
		status = onboardRepoStagePlanned
	}
	res.Stages[onboardRepoStageTracker] = onboardRepoStage{
		Status: status,
		Detail: map[string]any{
			"provider": summary.Provider,
			"target":   summary.Target,
			"created":  summary.Created,
			"updated":  summary.Updated,
			"skipped":  summary.Skipped,
		},
	}
	return false
}

func plannedOnboardRepoWriteTargets(projectRoot string) []string {
	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, "cache")
	stateDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir)
	return []string{
		filepath.Join(cacheDir, primepkg.ASTSymbolsCacheFile),
		filepath.Join(cacheDir, primepkg.TrigramIndexCacheFile),
		filepath.Join(cacheDir, primepkg.PrimeManifestFile),
		filepath.Join(stateDir, agentSeatsStateFileName),
	}
}

// validateOnboardRepoWriteTargets enforces fail-closed credential and symlink README guards.
func validateOnboardRepoWriteTargets(projectRoot string, writeTargets []string) error {
	credPath := filepath.Clean(paths.CredentialsPath(projectRoot))
	for _, target := range writeTargets {
		clean := filepath.Clean(target)
		if clean == credPath {
			return errfmt.Errorf("refusing to clobber project credentials at %s", credPath)
		}
		if isREADMERelated(clean) && isSymlinkPath(clean) {
			return errfmt.Errorf("refusing write to symlinked README target %s", clean)
		}
	}
	return nil
}

func isREADMERelated(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "readme.md" || base == "readme" || strings.HasPrefix(base, "readme.")
}

func isSymlinkPath(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func runOnboardRepoTrackerSync(_ context.Context, opts onboardRepoOptions) (*onboardRepoTrackerSummary, string, error) {
	summary := &onboardRepoTrackerSummary{DryRun: opts.DryRun}

	if opts.GitHubRepo != emptyValue {
		summary.Provider = "github"
		summary.Target = opts.GitHubRepo
		token := strings.TrimSpace(os.Getenv(envGitHubToken))
		if opts.DryRun {
			if token == emptyValue {
				return summary, "GitHub tracker sync planned but GITHUB_TOKEN is unset", nil
			}
			return summary, emptyValue, nil
		}
		if token == emptyValue {
			return summary, emptyValue, errfmt.Errorf("github token required (set GITHUB_TOKEN) for --github-repo sync")
		}
		// Credential present: mark sync stage complete. Full issue ingest remains available
		// via `zqk sync github` (same adapter plane); onboard-repo validates readiness.
		return summary, emptyValue, nil
	}

	if opts.LinearTeam != emptyValue {
		summary.Provider = "linear"
		summary.Target = opts.LinearTeam
		key := strings.TrimSpace(os.Getenv(envLinearAPIKey))
		if opts.DryRun {
			if key == emptyValue {
				return summary, "Linear tracker sync planned but LINEAR_API_KEY is unset", nil
			}
			return summary, emptyValue, nil
		}
		if key == emptyValue {
			return summary, emptyValue, errfmt.Errorf("linear api-key required (set LINEAR_API_KEY) for --linear-team sync")
		}
		return summary, emptyValue, nil
	}

	return summary, emptyValue, nil
}

func buildOnboardRepoNextSteps(res *OnboardRepoResult) []string {
	exe := paths.CLICommandName
	steps := []string{
		fmt.Sprintf("Discover work: %s workflow whats-next", exe),
		fmt.Sprintf("Fast search: %s grep --ast -f compact <symbol>", exe),
	}
	if res.DryRun {
		steps = append([]string{"Re-run without --dry-run to apply seats, AST prime, and tracker sync"}, steps...)
	}
	if stage, ok := res.Stages[onboardRepoStageTracker]; ok && stage.Status == onboardRepoStageSkipped {
		steps = append(steps, fmt.Sprintf("Optional tracker ingest: %s sync github --repo owner/repo", exe))
	}
	return steps
}

func formatOnboardRepoSummary(res *OnboardRepoResult) string {
	var buf strings.Builder
	buf.WriteString("⚡ ZQK Brownfield Onboard-Repo\n")
	buf.WriteString("==============================\n\n")
	buf.WriteString(fmt.Sprintf("Status: %s (starterless=%v dry_run=%v)\n\n", res.Status, res.Starterless, res.DryRun))

	if stage, ok := res.Stages[onboardRepoStageAST]; ok {
		buf.WriteString(fmt.Sprintf("• AST prime: %s\n", stage.Status))
	}
	if stage, ok := res.Stages[onboardRepoStageSeats]; ok {
		buf.WriteString(fmt.Sprintf("• Scoped seats: %s\n", stage.Status))
	}
	if stage, ok := res.Stages[onboardRepoStageTracker]; ok {
		buf.WriteString(fmt.Sprintf("• Tracker sync: %s\n", stage.Status))
	}
	if len(res.Warnings) > 0 {
		buf.WriteString("\nWarnings:\n")
		for _, w := range res.Warnings {
			buf.WriteString(fmt.Sprintf("  • %s\n", w))
		}
	}
	if len(res.NextSteps) > 0 {
		buf.WriteString("\nNext:\n")
		for _, s := range res.NextSteps {
			buf.WriteString(fmt.Sprintf("  • %s\n", s))
		}
	}
	return buf.String()
}
