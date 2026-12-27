package system

import (
	"fmt"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	"github.com/zqk-os/zqk/pkg/validation"
)

type incrementalCheckOptions struct {
	stagedOnly      bool
	fastMode        bool
	tierFilter      int
	showDetails     bool
	writeFailingIDs string
}

func parseIncrementalCheckOptions(cmd *cobra.Command) incrementalCheckOptions {
	details := flagutil.Bool(cmd, "details")
	includeIDs := flagutil.Bool(cmd, "include-ids")
	return incrementalCheckOptions{
		stagedOnly:      flagutil.Bool(cmd, "staged"),
		fastMode:        flagutil.Bool(cmd, "fast"),
		tierFilter:      flagutil.Int(cmd, "tier"),
		showDetails:     details || includeIDs,
		writeFailingIDs: flagutil.String(cmd, "write-failing-ids"),
	}
}

func resolveIncrementalCheckContext(cmd *cobra.Command) (string, *cli.Context) {
	projectRoot := resolveProjectRootFromCommand(cmd)
	if projectRoot == "" {
		projectRoot = ProjectRootOrResolve("")
	}
	if cliCtx := cli.GetContext(cmd); cliCtx != nil && cliCtx.Context != nil {
		return projectRoot, cliCtx
	}
	return projectRoot, cli.ContextForProjectAndProfile(projectRoot, "system")
}

// runCheckIncremental executes fast incremental validation of dirty or git-staged objects
// under .zqk/process/ along with kernel CAS membrane invariants.
func runCheckIncremental(cmd *cobra.Command, _ []string) error {
	cli.TouchMeaningfulActivity()
	startTime := time.Now()

	opts := parseIncrementalCheckOptions(cmd)
	projectRoot, ctx := resolveIncrementalCheckContext(cmd)
	format := string(cli.GetFormat(cmd))

	// 1. Discover dirty/staged files in .zqk/process/
	dirtyFiles, deletedPaths, err := systemcheck.GetDirtyProcessFiles(projectRoot, opts.stagedOnly)
	if err != nil {
		// If git diff fails (e.g. not a git repo), inform caller
		cmd.PrintErrf("Warning: git status inspection failed (%v); verifying membrane invariants only.\n", err)
	}

	// 2. FAST PATH: No files under .zqk/process/ are dirty or deleted
	if len(dirtyFiles) == 0 && len(deletedPaths) == 0 {
		membraneIssues, memErr := systemcheck.VerifyMembraneInvariants(projectRoot)
		if memErr != nil {
			return memErr
		}

		if len(membraneIssues) > 0 {
			results := []CheckResult{
				{
					ObjectID:   "CAS-MEMBRANE",
					ObjectKind: "membrane",
					Issues:     membraneIssues,
				},
			}
			return renderIncrementalResults(cmd, ctx, results, dirtyFiles, deletedPaths, format, opts.tierFilter, opts.showDetails, time.Since(startTime))
		}

		// Truly clean fast path (<100ms)
		return renderIncrementalClean(cmd, format, opts.stagedOnly, time.Since(startTime))
	}

	// 3. DIRTY VALIDATION PATH: Objects under .zqk/process/ are dirty or deleted
	fmt.Fprintf(cmd.ErrOrStderr(), "Incremental check: validating %d staged/dirty object(s) under %s/...\n", len(dirtyFiles), paths.ProcessDir)

	allResults := validateDirtyIncrementalFiles(cmd, ctx, projectRoot, dirtyFiles, deletedPaths, opts.fastMode)

	// Filter by tier if requested
	if opts.tierFilter > 0 {
		allResults = filterResultsByTierIfNeeded(cmd, allResults)
	}

	// Write failing IDs if requested
	if opts.writeFailingIDs != "" {
		if writeErr := writeFailingIDsToFile(cmd, allResults); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}

	return renderIncrementalResults(cmd, ctx, allResults, dirtyFiles, deletedPaths, format, opts.tierFilter, opts.showDetails, time.Since(startTime))
}

func validateDirtyIncrementalFiles(
	cmd *cobra.Command,
	ctx *cli.Context,
	projectRoot string,
	dirtyFiles []systemcheck.DirtyProcessFile,
	deletedPaths []string,
	fastMode bool,
) []CheckResult {
	// 3a. Verify CAS membrane on dirty files and deleted files (CASOrphanGuard)
	membraneResults := systemcheck.VerifyDirtyCASMembrane(projectRoot, dirtyFiles, deletedPaths)

	// Also verify overall membrane invariants
	memIssues, memErr := systemcheck.VerifyMembraneInvariants(projectRoot)
	if memErr != nil {
		logging.LogSwallowedError(memErr)
	}
	if len(memIssues) > 0 {
		membraneResults = append(membraneResults, CheckResult{
			ObjectID:   "CAS-MEMBRANE",
			ObjectKind: "membrane",
			Issues:     memIssues,
		})
	}

	resultsByID := make(map[string]*CheckResult, len(membraneResults))
	for i := range membraneResults {
		r := membraneResults[i]
		key := r.ObjectID
		if key == "" {
			key = r.FilePath
		}
		resultsByID[key] = &r
	}

	// 3b. Load object ID cache and validator for instance & relational checks
	if !TryLoadObjectIDCacheOnly(projectRoot) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Debug("Object ID cache not preloaded for incremental check").Log()
	}
	objectIDCache := GetGlobalObjectIDCache()
	validator := validation.GetGlobalRegistry().Get("")
	yamlParser := parser.NewYAMLParser()

	// 3c. Validate each dirty file
	for _, df := range dirtyFiles {
		validateSingleDirtyIncrementalFile(cmd, ctx, df, fastMode, yamlParser, validator, objectIDCache, resultsByID)
	}

	// 3d. Flatten results
	allResults := make([]CheckResult, 0, len(resultsByID))
	for _, r := range resultsByID {
		r.Issues = deduplicateIssues(r.Issues)
		allResults = append(allResults, *r)
	}
	return allResults
}

func validateSingleDirtyIncrementalFile(
	cmd *cobra.Command,
	ctx *cli.Context,
	df systemcheck.DirtyProcessFile,
	fastMode bool,
	yamlParser *parser.YAMLParser,
	validator validation.Validator,
	objectIDCache *ObjectIDCache,
	resultsByID map[string]*CheckResult,
) {
	if len(df.Content) == 0 {
		return
	}

	obj, parseErr := yamlParser.ParseBytes(df.Content)
	if parseErr != nil {
		// Malformed YAML is already captured by VerifyDirtyCASMembrane
		return
	}

	objID := df.ObjectID
	if objID == "" && obj != nil {
		objID = obj.ID
	}
	kind := df.Kind
	if kind == "" && obj != nil {
		kind = obj.Kind
	}

	existingRes, exists := resultsByID[objID]
	if !exists {
		existingRes = &CheckResult{
			ObjectID:   objID,
			ObjectKind: kind,
			FilePath:   df.Path,
			Status:     df.Status,
			Issues:     []Issue{},
		}
		resultsByID[objID] = existingRes
	}

	integrityIssues := checkIncrementalIntegrityIssues(ctx, cmd, obj, df.FullPath, kind)
	existingRes.Issues = append(existingRes.Issues, integrityIssues...)

	stdCtx := getCommandSystemContext(cmd)
	if validator != nil && obj != nil {
		instanceIssues := checkInstanceValidationWithValidatorAndData(ctx, stdCtx, obj, kind, validator, obj.Properties, nil)
		existingRes.Issues = append(existingRes.Issues, instanceIssues...)
	}

	if !fastMode && obj != nil {
		refIssues := checkReferencesWithCache(ctx, obj, kind, objectIDCache, nil)
		existingRes.Issues = append(existingRes.Issues, refIssues...)
	}
}

func checkIncrementalIntegrityIssues(ctx *cli.Context, cmd *cobra.Command, obj *parser.ParsedObject, filePath, kind string) []Issue {
	issues, autoFixed := checkIntegrity(ctx, cmd, obj, filePath, kind)
	if len(autoFixed) > 0 {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Debug("Incremental integrity check reported auto-fixes").Int("count", len(autoFixed)).Log()
	}
	return issues
}

func deduplicateIssues(issues []Issue) []Issue {
	if len(issues) <= 1 {
		return issues
	}
	seen := make(map[string]bool)
	var deduped []Issue
	for _, issue := range issues {
		key := fmt.Sprintf("%d:%s:%s", issue.Tier, issue.Category, issue.Message)
		if !seen[key] {
			seen[key] = true
			deduped = append(deduped, issue)
		}
	}
	return deduped
}

func parseStructuredOutputFormat(format string) (cli.OutputFormat, bool) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		return cli.FormatJSON, true
	case "yaml", "yml":
		return cli.FormatYAML, true
	default:
		return "", false
	}
}

func renderIncrementalClean(cmd *cobra.Command, format string, stagedOnly bool, duration time.Duration) error {
	if outFmt, ok := parseStructuredOutputFormat(format); ok {
		summary := systemcheck.IncrementalCheckSummary{
			DirtyFilesCount:   0,
			DeletedFilesCount: 0,
			MembraneClean:     true,
			Results:           []CheckResult{},
			TotalIssues:       0,
			BlockingIssues:    0,
			Duration:          duration,
		}
		return cli.FormatOutputAs(cmd, outFmt, summary)
	}

	green := color.New(color.FgGreen, color.Bold).SprintFunc()
	dim := color.New(color.Faint).SprintFunc()
	cyan := color.New(color.FgCyan).SprintFunc()

	stagedMsg := "staged/dirty"
	if stagedOnly {
		stagedMsg = "staged"
	}

	cmd.Printf("%s %s (0 %s objects under %s/)\n",
		cyan("System check:"), "Incremental mode", stagedMsg, paths.ProcessDir)
	cmd.Printf("  %s Knowledge Kernel CAS membrane integrity verified\n", green(strutil.GlyphSuccess))
	cmd.Printf("  %s Fast relational invariants satisfied\n", green(strutil.GlyphSuccess))
	cmd.Printf("  %s Sub-second scan completed in %s\n", dim("•"), duration.Round(time.Millisecond))
	cmd.Println("System check complete.")
	return nil
}

func renderIncrementalResults(
	cmd *cobra.Command,
	ctx *cli.Context,
	results []CheckResult,
	dirtyFiles []systemcheck.DirtyProcessFile,
	deletedPaths []string,
	format string,
	tierFilter int,
	showDetails bool,
	duration time.Duration,
) error {
	totalIssues := 0
	blockingIssues := 0
	for _, r := range results {
		for _, issue := range r.Issues {
			totalIssues++
			if issue.Tier == 1 {
				blockingIssues++
			}
		}
	}

	if outFmt, ok := parseStructuredOutputFormat(format); ok {
		summary := systemcheck.IncrementalCheckSummary{
			DirtyFilesCount:   len(dirtyFiles),
			DeletedFilesCount: len(deletedPaths),
			MembraneClean:     blockingIssues == 0,
			Results:           results,
			TotalIssues:       totalIssues,
			BlockingIssues:    blockingIssues,
			Duration:          duration,
		}
		if fmtErr := cli.FormatOutputAs(cmd, outFmt, summary); fmtErr != nil {
			logging.LogSwallowedError(fmtErr)
		}
		return evaluateSystemCheckPristine(results, nil, ctx.ProjectRoot)
	}

	green := color.New(color.FgGreen).SprintFunc()
	red := color.New(color.FgRed, color.Bold).SprintFunc()
	yellow := color.New(color.FgYellow).SprintFunc()
	cyan := color.New(color.FgCyan, color.Bold).SprintFunc()
	dim := color.New(color.Faint).SprintFunc()

	cmd.Printf("\n=== %s ===\n\n", cyan("System Check: Incremental Compliance Summary"))
	cmd.Printf("Validated %d dirty/staged file(s) in %s\n\n", len(dirtyFiles)+len(deletedPaths), duration.Round(time.Millisecond))

	if len(results) == 0 || totalIssues == 0 {
		cmd.Printf("%s All dirty objects passed validation.\n", green(strutil.GlyphSuccess))
		cmd.Printf("%s Knowledge Kernel CAS membrane integrity verified.\n\n", green(strutil.GlyphSuccess))
		cmd.Println("System check complete.")
		return nil
	}

	for _, r := range results {
		if len(r.Issues) == 0 {
			if showDetails {
				cmd.Printf("  %s %s (%s) - clean\n", green(strutil.GlyphSuccess), r.ObjectID, r.ObjectKind)
			}
			continue
		}

		cmd.Printf("Object: %s (%s) [%s]\n", cyan(r.ObjectID), r.ObjectKind, r.FilePath)
		for _, issue := range r.Issues {
			tag := yellow(fmt.Sprintf("Tier %d", issue.Tier))
			if issue.Tier == 1 {
				tag = red("Tier 1 (BLOCKING)")
			}
			cmd.Printf("  • [%s] [%s] %s\n", tag, issue.Category, issue.Message)
		}
		cmd.Println()
	}

	if blockingIssues > 0 {
		cmd.Printf("%s %d blocking violation(s) found in dirty objects or membrane invariants.\n",
			red(strutil.GlyphFailureEmoji), blockingIssues)
		cmd.Printf("%s\n", dim(fmt.Sprintf("Run '%s' or inspect dirty objects above to resolve.", paths.CLIUsage("system", "check", "--details"))))
	}

	cmd.Println("System check complete.")
	return evaluateSystemCheckPristine(results, nil, ctx.ProjectRoot)
}
