package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/zqk-os/zqk/pkg/diskusage"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentdelivery"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

func checkBoolFlag(cmd *cobra.Command, name string) bool {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	v, err := cmd.Flags().GetBool(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return false
	}
	return v
}

func checkStringFlag(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return ""
	}
	v, err := cmd.Flags().GetString(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return ""
	}
	return v
}

func checkIntFlag(cmd *cobra.Command, name string) int {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return 0
	}
	v, err := cmd.Flags().GetInt(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return 0
	}
	return v
}

func outputResults(cmd *cobra.Command, ctx *cli.Context, results []CheckResult, buffer *AuditEventBuffer, staleCASResult *StaleCASCleanupResult, runIssues *ValidationRunIssues) error {
	return outputResultsWithUnfiltered(cmd, ctx, results, nil, buffer, staleCASResult, runIssues)
}

func outputResultsWithUnfiltered(cmd *cobra.Command, ctx *cli.Context, results, unfilteredResults []CheckResult, buffer *AuditEventBuffer, staleCASResult *StaleCASCleanupResult, runIssues *ValidationRunIssues) error {
	autoFix := resolveEffectiveAutoFix(cmd, results)
	opCtx := commandContextOrBackground(cmd)
	if err := opCtx.Err(); err != nil {
		return err
	}
	var err error
	results, err = enrichOutputResults(opCtx, cmd, ctx, results, autoFix)
	if err != nil {
		return err
	}
	if len(unfilteredResults) > 0 && cmd != nil {
		if layer, layerErr := cmd.Flags().GetInt("layer"); layerErr == nil && layer >= 0 && layer <= 3 {
			unfilteredResults = filterResultsByLayer(unfilteredResults, layer)
		}
	}

	// Full-kernel live green ⇒ pending AUTOFIX-*.json are stale snapshots; clear before
	// summaries so JSON/YAML/table do not keep reporting pending_autofix_batches blockers.
	maybeClearStaleAutofixBatchesAfterLiveGreen(cmd, ctx.ProjectRoot, results)

	if cli.GetFormat(cmd) == "ids" {
		return outputResultsIDs(cmd, results)
	}

	results, err = applyPostCheckResultActions(cmd, ctx, results)
	if err != nil {
		return err
	}

	outputCtx, err := initializeOutputResultsContext(cmd, ctx, buffer)
	if err != nil {
		return err
	}
	outputCtx.UnfilteredResults = unfilteredResults
	if staleCASResult != nil {
		outputCtx.StaleCASCleanupResult = staleCASResult
	}
	if runIssues != nil {
		outputCtx.RunIssues = runIssues
	}

	return renderCheckOutputAndEvaluate(cmd, ctx, results, outputCtx)
}

func resolveEffectiveAutoFix(cmd *cobra.Command, results []CheckResult) bool {
	autoFix := checkBoolFlag(cmd, "auto-fix")
	if !autoFix || cmd == nil || !checkBoolFlag(cmd, "auto-fix-scheduler") {
		return autoFix
	}
	autoFixableCount := 0
	for _, r := range results {
		for _, issue := range r.Issues {
			if IsIssueFixableForBatch(issue) {
				autoFixableCount++
			}
		}
	}
	if autoFixableCount >= 10 { // validationAutoFixBatchThreshold is 10
		// Disable file deletion in detectOrphanedFiles because auto-fixes are processed asynchronously in the background.
		// Deleting them now would cause a race condition with background scheduler jobs.
		return false
	}
	return autoFix
}

func enrichOutputResults(opCtx context.Context, cmd *cobra.Command, ctx *cli.Context, results []CheckResult, autoFix bool) ([]CheckResult, error) {
	results, orphanErr := detectOrphanedFilesWithContext(opCtx, cmd, ctx.ProjectRoot, results, autoFix)
	if orphanErr != nil {
		return nil, orphanErr
	}
	results = appendTrackedKeystoreResults(cmd, ctx.ProjectRoot, results)
	results = appendCredentialsIntegrityResults(cmd, ctx.ProjectRoot, results)
	results = appendJournalChainIntegrityResults(cmd, ctx.ProjectRoot, results)
	results, agentIDErr := appendAgentIdentityCheckResultsWithContext(opCtx, cmd, ctx.ProjectRoot, results)
	if agentIDErr != nil {
		return nil, agentIDErr
	}
	results = appendBuiltinSpecsFreshnessResults(cmd, ctx.ProjectRoot, results)

	if layer, err := cmd.Flags().GetInt("layer"); err == nil && layer >= 0 && layer <= 3 {
		results = filterResultsByLayer(results, layer)
	}
	return results, nil
}

func outputResultsIDs(cmd *cobra.Command, results []CheckResult) error {
	ids := make([]string, 0, len(results))
	for _, r := range results {
		ids = append(ids, r.ObjectID)
	}
	delim := checkStringFlag(cmd, "delimiter")
	if delim == "" {
		delim = "\n"
	} else {
		delim = strings.ReplaceAll(delim, "\\n", "\n")
		delim = strings.ReplaceAll(delim, "\\t", "\t")
		delim = strings.ReplaceAll(delim, "\\r", "\r")
	}
	output := strings.Join(ids, delim)
	if len(ids) > 0 {
		if strings.HasSuffix(delim, "\n") {
			output += delim
		} else {
			output += "\n"
		}
	}
	return cli.WriteOutput(cmd, []byte(output))
}

func applyPostCheckResultActions(cmd *cobra.Command, ctx *cli.Context, results []CheckResult) ([]CheckResult, error) {
	if checkBoolFlag(cmd, "unresolvable-only") {
		specLoader := objects.NewSpecLoader(ctx.ProjectRoot)
		logger := logging.GetLoggerFromProfile(ctx.Profile)
		resolver := NewViolationResolver(ctx.ProjectRoot, specLoader, logger)

		snapshot := &CheckSnapshot{
			Results: results,
		}
		filteredSnapshot, err := resolver.FilterResolvableViolations(snapshot)
		if err != nil {
			return nil, errfmt.Newf("failed to filter resolvable violations").Wrap(err)
		}
		results = filteredSnapshot.Results
	}
	if checkBoolFlag(cmd, "warnings-only") {
		results = filterWarningsOnlyResults(results)
	}
	if dispatchTo := checkStringFlag(cmd, "dispatch-to"); dispatchTo != "" {
		if err := dispatchViolationsToInbox(ctx.ProjectRoot, results, dispatchTo); err != nil {
			logger := logging.GetLoggerFromProfile(ctx.Profile)
			logging.Fluent(logger).Warn("Failed to dispatch violations to inbox").
				WithError(err).
				Log()
		}
	}
	if checkBoolFlag(cmd, "auto-remedy") {
		applyAutoRemedyWALReconciliation(ProjectRootOrResolve(ctx.ProjectRoot), results)
	}
	return results, nil
}

func renderCheckOutputAndEvaluate(cmd *cobra.Command, ctx *cli.Context, results []CheckResult, outputCtx *OutputResultsContext) error {
	// Write Tier 1 failing IDs for fast re-check (--write-failing-ids)
	if err := writeFailingIDsToFile(cmd, results); err != nil {
		logger := logging.GetLoggerFromProfile(ctx.Profile)
		logging.Fluent(logger).Warn("Failed to write failing IDs file").
			WithError(err).
			Log()
	}

	// Opt-in --notify: wake seat when thresholds trip (all output formats).
	maybeNotifySystemCheckWake(cmd, ctx.ProjectRoot, results)

	// Refresh .zqk/logs/system-check.json cache on full kernel checks so whats-next
	// reads fresh compliance counts instead of an expired snapshot.
	maybePersistSystemCheckCache(cmd, ctx.ProjectRoot, results, outputCtx)

	if err := handleSnapshot(cmd, ctx, results, outputCtx.SnapshotPath); err != nil {
		return err
	}

	if err := dispatchFormattedCheckOutput(cmd, ctx, results, outputCtx); err != nil {
		return err
	}
	return evaluateSystemCheckPristine(results, outputCtx.RunIssues, ctx.ProjectRoot, outputResultsOptions(outputCtx))
}

func dispatchFormattedCheckOutput(cmd *cobra.Command, ctx *cli.Context, results []CheckResult, outputCtx *OutputResultsContext) error {
	if err := handleTableFormat(cmd, ctx, results, outputCtx); err != nil {
		return err
	}
	if outputCtx.Format == cli.FormatTable || outputCtx.FormatStr == "table" {
		return nil
	}

	if err := handleStreamingFormat(cmd, ctx, results, outputCtx); err != nil {
		return err
	}
	if outputCtx.Handler != nil && outputCtx.Handler.IsStreaming() {
		return nil
	}

	if err := handleNonStreamingFormat(cmd, results, outputCtx); err != nil {
		return err
	}
	if outputCtx.Handler != nil && !outputCtx.Handler.IsStreaming() {
		return nil
	}

	return handleLegacyFormat(cmd, ctx, results, outputCtx)
}

// countUnprocessedAutofixBatches returns the number of AUTOFIX-*.json files under .zqk/autofix/
// that have not yet been processed (i.e. not renamed to FIXED_/PROCESSED_). Used so system check
// does not report "healthy" when fixes were batched but never applied.
func countUnprocessedAutofixBatches(projectRoot string) int {
	if projectRoot == emptyValue {
		return 0
	}
	autofixDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.AutofixDir)
	entries, err := fileutil.ReadDir(autofixDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "AUTOFIX-") && strings.HasSuffix(name, ".json") {
			n++
		}
	}
	return n
}

// clearUnprocessedAutofixBatchesWhenGreen removes any AUTOFIX-*.json under .zqk/autofix/ so that
// "system check green" implies "0 unprocessed autofix files". Call only when the check has
// reported all violations resolved (no tier-1/2/3 issues and no pending batches at report time).
// Keeps FIXED_/PROCESSED_ files untouched.
func clearUnprocessedAutofixBatchesWhenGreen(projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	autofixDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.AutofixDir)
	entries, err := fileutil.ReadDir(autofixDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "AUTOFIX-") && strings.HasSuffix(name, ".json") {
			if err := fileutil.Remove(filepath.Join(autofixDir, name)); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}
}

// maybePersistSystemCheckCache refreshes .zqk/logs/system-check.json after a full,
// unfiltered kernel check so whats-next ambient health stays fresh regardless of
// whether the caller passed --format json -o .zqk/logs/system-check.json.
func maybePersistSystemCheckCache(cmd *cobra.Command, projectRoot string, results []CheckResult, outputCtx *OutputResultsContext) {
	if projectRoot == emptyValue || len(results) == 0 || !systemCheckIsFullKernelScan(cmd) || checkFastModeEnabled(cmd) {
		return
	}
	if cmd != nil {
		if layer, err := cmd.Flags().GetInt("layer"); err == nil && layer >= 0 && layer <= 3 {
			return
		}
		if unresolvableOnly, err := cmd.Flags().GetBool("unresolvable-only"); err == nil && unresolvableOnly {
			return
		}
		if warningsOnly, err := cmd.Flags().GetBool("warnings-only"); err == nil && warningsOnly {
			return
		}
	}
	var bufCount int
	var bufSummary map[string]int
	if outputCtx != nil {
		bufCount = outputCtx.BufferCount
		bufSummary = outputCtx.BufferSummary
	}
	compact := PrepareCompactCheckOutputData(cmd, results, bufCount, bufSummary, projectRoot)
	data, err := json.MarshalIndent(compact, "", "  ")
	if err != nil {
		return
	}
	logDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		return
	}
	cachePath := filepath.Join(logDir, "system-check.json")
	if err := fileutil.WriteStandardFile(cachePath, append(data, '\n')); err != nil {
		logging.LogSwallowedError(err)
	}
}

// compactCheckEntry is one object in the compact JSON cache: id, path (normalized), issues. Kind is the bucket key.
type compactCheckEntry struct {
	ID        string   `json:"id"`
	Path      string   `json:"path"` // relative to project root to minimize size
	Issues    []Issue  `json:"issues,omitempty"`
	AutoFixed []string `json:"auto_fixed,omitempty"`
}

type compactCheckSummary struct {
	TotalObjects          int                                  `json:"total_objects"`
	PublicObjects         int                                  `json:"public_objects"`
	InternalObjects       int                                  `json:"internal_objects"`
	TotalIssues           int                                  `json:"total_issues"`
	BlockingIssues        int                                  `json:"blocking_issues"`
	PublicBlocking        int                                  `json:"public_blocking"`
	InternalBlocking      int                                  `json:"internal_blocking"`
	Warnings              int                                  `json:"warnings"`
	PublicWarnings        int                                  `json:"public_warnings"`
	InternalWarnings      int                                  `json:"internal_warnings"`
	Informational         int                                  `json:"informational"`
	PublicInformational   int                                  `json:"public_informational"`
	InternalInformational int                                  `json:"internal_informational"`
	Recommendations       int                                  `json:"recommendations"`
	ErrorStatusObjects    int                                  `json:"error_status_objects"`
	AutoFixed             int                                  `json:"auto_fixed"`
	GhostRefCount         int                                  `json:"ghost_ref_count,omitempty"`
	PendingAutofixBatches int                                  `json:"pending_autofix_batches,omitempty"`
	AuditEventsBuffered   int                                  `json:"audit_events_buffered,omitempty"`
	AuditEventsSummary    map[string]int                       `json:"audit_events_summary,omitempty"`
	IOResourceTelemetry   *resourcehygiene.IOResourceTelemetry `json:"io_resource_telemetry,omitempty"`
}

func appendOutputCASInventory(cmd *cobra.Command, projectRoot string, results []CheckResult) ([]CheckResult, caspkg.CASDuplicateIDInventory) {
	updated, casDupInv, revOrphanInv := appendOutputCASAndReverseRefInventories(cmd, projectRoot, results)
	_ = revOrphanInv
	return updated, casDupInv
}

func tallyCompactSummary(results []CheckResult, summary *compactCheckSummary) {
	internalByKind := make(map[string]bool, 32)
	for _, result := range results {
		isInternal, seen := internalByKind[result.ObjectKind]
		if !seen {
			isInternal = isInternalKind(result.ObjectKind)
			internalByKind[result.ObjectKind] = isInternal
		}
		when.When(func() bool { return isInternal }).Then(func() { summary.InternalObjects++ }).OrElse(func() { summary.PublicObjects++ }).Run()
		summary.AutoFixed += len(result.AutoFixed)
		if result.Status == objects.ObjectStatusError {
			summary.ErrorStatusObjects++
		}
		for _, issue := range result.Issues {
			summary.TotalIssues++
			if issue.Category == "GhostRef" {
				summary.GhostRefCount++
			}
			switch issue.Tier {
			case 1:
				summary.BlockingIssues++
				when.When(func() bool { return isInternal }).Then(func() { summary.InternalBlocking++ }).OrElse(func() { summary.PublicBlocking++ }).Run()
			case 2:
				summary.Warnings++
				when.When(func() bool { return isInternal }).Then(func() { summary.InternalWarnings++ }).OrElse(func() { summary.PublicWarnings++ }).Run()
			case 3:
				summary.Informational++
				when.When(func() bool { return isInternal }).Then(func() { summary.InternalInformational++ }).OrElse(func() { summary.PublicInformational++ }).Run()
			case 4:
				summary.Recommendations++
			}
		}
	}
}

func buildCompactCheckMessage(partial bool, bufferCount int) string {
	switch {
	case partial && bufferCount > 0:
		return checkFastPartialVerdict + ". " + fmt.Sprintf("Note: %d audit event(s) are being buffered and will be written/flushed after this operation completes.", bufferCount)
	case partial:
		return checkFastPartialVerdict
	case bufferCount > 0:
		return fmt.Sprintf("Note: %d audit event(s) are being buffered and will be written/flushed after this operation completes. Run the command again to see final audit event counts.", bufferCount)
	default:
		return ""
	}
}

// PrepareCompactCheckOutputData returns output data for JSON format: summary + results_by_kind (bucketed, paths normalized).
// Used by the format handler so the written cache (e.g. .zqk/pre-commit/system-check.json) is compact.
func PrepareCompactCheckOutputData(cmd *cobra.Command, results []CheckResult, bufferCount int, bufferSummary map[string]int, projectRoot string) any {
	summary := compactCheckSummary{
		TotalObjects: len(results),
	}
	opCtx := commandContextOrBackground(cmd)
	if projectRoot != emptyValue {
		if ioTel, err := resourcehygiene.InspectIOResources(opCtx, projectRoot); err == nil {
			summary.IOResourceTelemetry = ioTel
		}
	}
	results, casDupInv := appendOutputCASInventory(cmd, projectRoot, results)
	tallyCompactSummary(results, &summary)

	if bufferCount > 0 {
		summary.AuditEventsBuffered = bufferCount
		summary.AuditEventsSummary = bufferSummary
	}
	// Unprocessed autofix batches mean fixes were never applied; do not report healthy (POL-CODE-005)
	if pending := countUnprocessedAutofixBatches(projectRoot); pending > 0 {
		summary.BlockingIssues++
		summary.InternalBlocking++
		summary.PendingAutofixBatches = pending
	}
	draftInv := storage.InventoryObjectDraftPlane(projectRoot)
	// Dual-plane split-brain: draft + CAS for same id → Get sees draft, check sees CAS.
	if n := len(draftInv.DualPlaneIDs); n > 0 {
		summary.BlockingIssues += n
		summary.PublicBlocking += n
		summary.TotalIssues += n
	}
	partial := checkFastModeEnabled(cmd)
	return struct {
		Summary          interface{}                        `json:"summary"`
		ResultsByKind    map[string][]compactCheckEntry     `json:"results_by_kind"`
		ObjectDraftPlane *storage.ObjectDraftPlaneInventory `json:"object_draft_plane,omitempty"`
		CASDuplicateIDs  *caspkg.CASDuplicateIDInventory    `json:"cas_duplicate_ids,omitempty"`
		PartialCheck     bool                               `json:"partial_check,omitempty"`
		Message          string                             `json:"message,omitempty"`
	}{
		Summary:          summary,
		ResultsByKind:    buildResultsByKind(results, projectRoot),
		ObjectDraftPlane: objectDraftPlaneInventoryPtr(draftInv),
		CASDuplicateIDs:  caspkg.CASDuplicateIDInventoryPtr(casDupInv),
		PartialCheck:     partial,
		Message:          buildCompactCheckMessage(partial, bufferCount),
	}
}

func objectDraftPlaneInventoryPtr(inv storage.ObjectDraftPlaneInventory) *storage.ObjectDraftPlaneInventory {
	if inv.Total == 0 {
		return nil
	}
	out := inv
	return &out
}

// buildResultsByKind buckets results by kind and normalizes file paths to reduce character count.
// Paths are stored relative to projectRoot (e.g. ".zqk/process/audit/..." instead of full absolute path).
func buildResultsByKind(results []CheckResult, projectRoot string) map[string][]compactCheckEntry {
	byKind := make(map[string][]compactCheckEntry)
	prefix := filepath.Clean(projectRoot)
	if prefix != emptyValue && !strings.HasSuffix(prefix, string(fileutil.PathSeparator)) {
		prefix += string(fileutil.PathSeparator)
	}
	for _, r := range results {
		path := r.FilePath
		if prefix != emptyValue && (path == prefix || strings.HasPrefix(path, prefix)) {
			path = strings.TrimPrefix(path, prefix)
			path = filepath.ToSlash(path)
		}
		entry := compactCheckEntry{ID: r.ObjectID, Path: path, Issues: r.Issues}
		if len(r.AutoFixed) > 0 {
			entry.AutoFixed = r.AutoFixed
		}
		byKind[r.ObjectKind] = append(byKind[r.ObjectKind], entry)
	}
	return byKind
}

func outputJSON(cmd *cobra.Command, results []CheckResult, bufferCount int, bufferSummary map[string]int) error {
	projectRoot := resolveProjectRootFromCommand(cmd)
	output := PrepareCompactCheckOutputData(cmd, results, bufferCount, bufferSummary, projectRoot)
	return cli.FormatOutputAs(cmd, cli.FormatJSON, output)
}
func outputJSONL(cmd *cobra.Command, results []CheckResult, bufferCount int, bufferSummary map[string]int) error {
	// Don't create file if there are no results and no buffer info
	// This prevents creating empty files when there's nothing to write
	if len(results) == 0 && bufferCount == 0 {
		outputPath := cli.GetOutputPath(cmd)
		if outputPath != emptyValue {
			// No results and no buffer info - don't create empty file
			return nil
		}
		// If outputting to stdout, still return (nothing to write)
		return nil
	}

	outputPath := cli.GetOutputPath(cmd)
	var writer io.Writer
	if outputPath != emptyValue {
		file, err := fileutil.Create(outputPath)
		if err != nil {
			return errfmt.Newf("failed to create output file").Wrap(err)
		}
		defer file.Close()
		writer = file
	} else {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = pkgctx.NewSystemContext()
		}
		writer = logging.GetCommandOutputWriter(ctx)
	}

	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false) // Don't escape HTML characters for cleaner output

	// Output each result as a separate JSON object on its own line
	for _, result := range results {
		if err := encoder.Encode(result); err != nil {
			ctx := cli.GetContext(cmd)
			logger := logging.GetLoggerFromProfile(ctx.Profile)
			logging.Fluent(logger).Error("Error encoding JSONL", err).Log()
			return errfmt.Newf("failed to encode JSONL").Wrap(err)
		}
	}

	// If there's buffer information, output it as a final line
	if bufferCount > 0 {
		bufferInfo := map[string]any{
			objects.FieldKeyType:    "buffer_info",
			"audit_events_buffered": bufferCount,
			"audit_events_summary":  bufferSummary,
			"message":               fmt.Sprintf("Note: %d audit event(s) are being buffered and will be written/flushed after this operation completes. Run the command again to see final audit event counts.", bufferCount),
		}
		if err := encoder.Encode(bufferInfo); err != nil {
			ctx := cli.GetContext(cmd)
			logger := logging.GetLoggerFromProfile(ctx.Profile)
			logging.Fluent(logger).Error("Error encoding buffer info", err).Log()
			return errfmt.Newf("failed to encode buffer info").Wrap(err)
		}
	}

	return nil
}
func outputYAML(cmd *cobra.Command, results []CheckResult, bufferCount int, bufferSummary map[string]int) error {
	projectRoot := resolveProjectRootFromCommand(cmd)

	// Create a structured output object
	output := struct {
		Summary struct {
			TotalObjects          int            `yaml:"total_objects"`
			TotalIssues           int            `yaml:"total_issues"`
			BlockingIssues        int            `yaml:"blocking_issues"`
			Warnings              int            `yaml:"warnings"`
			Informational         int            `yaml:"informational"`
			Recommendations       int            `yaml:"recommendations"`
			AutoFixed             int            `yaml:"auto_fixed"`
			PendingAutofixBatches int            `yaml:"pending_autofix_batches,omitempty"`
			AuditEventsBuffered   int            `yaml:"audit_events_buffered,omitempty"`
			AuditEventsSummary    map[string]int `yaml:"audit_events_summary,omitempty"`
		} `yaml:"summary"`
		Results          []CheckResult                      `yaml:"results"`
		ObjectDraftPlane *storage.ObjectDraftPlaneInventory `yaml:"object_draft_plane,omitempty"`
		CASDuplicateIDs  *caspkg.CASDuplicateIDInventory    `yaml:"cas_duplicate_ids,omitempty"`
		Message          string                             `yaml:"message,omitempty"`
	}{}

	// Calculate summary statistics
	output.Summary.TotalObjects = len(results)
	var casDupInv caspkg.CASDuplicateIDInventory
	results, casDupInv = appendOutputCASInventory(cmd, projectRoot, results)
	for _, result := range results {
		output.Summary.AutoFixed += len(result.AutoFixed)
		for _, issue := range result.Issues {
			output.Summary.TotalIssues++
			switch issue.Tier {
			case 1:
				output.Summary.BlockingIssues++
			case 2:
				output.Summary.Warnings++
			case 3:
				output.Summary.Informational++
			case 4:
				output.Summary.Recommendations++
			}
		}
	}
	if pending := countUnprocessedAutofixBatches(projectRoot); pending > 0 {
		output.Summary.BlockingIssues++
		output.Summary.PendingAutofixBatches = pending
	}
	draftInv := storage.InventoryObjectDraftPlane(projectRoot)
	if n := len(draftInv.DualPlaneIDs); n > 0 {
		output.Summary.BlockingIssues += n
		output.Summary.TotalIssues += n
	}
	output.ObjectDraftPlane = objectDraftPlaneInventoryPtr(draftInv)
	output.CASDuplicateIDs = caspkg.CASDuplicateIDInventoryPtr(casDupInv)

	output.Results = results

	// Add audit event buffer information
	if bufferCount > 0 {
		output.Summary.AuditEventsBuffered = bufferCount
		output.Summary.AuditEventsSummary = bufferSummary
		output.Message = fmt.Sprintf("Note: %d audit event(s) are being buffered and will be written/flushed after this operation completes. Run the command again to see final audit event counts.", bufferCount)
	}

	return cli.FormatOutputAs(cmd, cli.FormatYAML, output)
}
func outputTable(cmd *cobra.Command, ctx *cli.Context, results []CheckResult, bufferCount int, bufferSummary map[string]int, staleCASResult *StaleCASCleanupResult, runIssues *ValidationRunIssues) error {
	return outputTableWithUnfiltered(cmd, ctx, results, nil, bufferCount, bufferSummary, staleCASResult, runIssues)
}

func outputTableWithUnfiltered(cmd *cobra.Command, ctx *cli.Context, results, unfilteredResults []CheckResult, bufferCount int, bufferSummary map[string]int, staleCASResult *StaleCASCleanupResult, runIssues *ValidationRunIssues) error {
	var buf strings.Builder

	projectRoot := resolveProjectRootFromCommand(cmd)

	tierFilter := checkIntFlag(cmd, "tier")
	tierFilterActive := tierFilter > 0
	terminalWidth := getTerminalWidth()

	opCtx := commandContextOrBackground(cmd)
	if err := opCtx.Err(); err != nil {
		return err
	}
	if !checkFastModeEnabled(cmd) && cmd != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "Verifying CAS duplicate IDs across index...")
	}
	var casDupInv caspkg.CASDuplicateIDInventory
	var revOrphanInv ReverseRefOrphanInventory
	var invErr error
	results, casDupInv, revOrphanInv, invErr = appendOutputCASAndReverseRefInventoriesWithContext(opCtx, cmd, projectRoot, results)
	if invErr != nil {
		return invErr
	}

	if cmd != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "Formatting compliance summary...")
	}

	// Group results by tier
	tier1, tier2, tier3, tier4, clean := groupResultsByTier(results)

	// Separate public and internal
	grouped := &TierGroupedResults{
		Tier1: tier1,
		Tier2: tier2,
		Tier3: tier3,
		Tier4: tier4,
		Clean: clean,
	}
	separatePublicAndInternal(grouped)

	// Draft-plane objects have not met the obligations to cross the CAS membrane, so they
	// precede the layered summary: Layers 0-3 only describe objects inside the membrane.
	writeObjectDraftPlaneSummary(&buf, projectRoot)
	writeLayeredSummaryWithUnfiltered(&buf, results, unfilteredResults, cmd)
	writeCASDuplicateIDSummary(&buf, casDupInv)
	writeReverseRefOrphanSummary(&buf, revOrphanInv)
	writeIOResourceHygieneSummaryWithContext(&buf, opCtx, projectRoot)
	writeRemedySummaryWithContext(&buf, opCtx, cmd, projectRoot, results)

	// Pending count may already have been cleared by maybeClearStaleAutofixBatchesAfterLiveGreen.
	pendingAutofixBatches := countUnprocessedAutofixBatches(projectRoot)
	liveClean := len(grouped.PublicTier1)+len(grouped.InternalTier1)+len(grouped.PublicTier2)+len(grouped.InternalTier2)+len(grouped.PublicTier3)+len(grouped.InternalTier3) == 0
	allViolationsResolved := liveClean && pendingAutofixBatches == 0
	if pendingAutofixBatches > 0 {
		writeUnprocessedAutofixBatches(&buf, pendingAutofixBatches, terminalWidth)
	}
	// The pass line must match the exit code. Preliminary objects on CAS are Layer 0
	// blockers even when they have no tier issues yet, so a green banner plus exit 2
	// is a split verdict.
	checkVerdict := evaluateSystemCheckPristine(results, runIssues, projectRoot)
	if systemCheckMayClaimPass(tierFilterActive, allViolationsResolved, checkVerdict) {
		writeSystemCheckPassBanner(&buf, cmd, results)
	}

	// Output details
	if ctx.Verbose {
		buf.WriteString("\n=== Detailed Check Results ===\n\n")
		writeTier1Details(&buf, grouped, terminalWidth, ctx)
		writeTier2Details(&buf, grouped, terminalWidth)
		writeTier3Details(&buf, grouped, terminalWidth, ctx)
		writeDetailedStatistics(&buf, results, grouped)
	} else if tierFilterActive {
		switch tierFilter {
		case 1:
			writeTier1Details(&buf, grouped, terminalWidth, ctx)
		case 2:
			writeTier2Details(&buf, grouped, terminalWidth)
		case 3:
			writeTier3Details(&buf, grouped, terminalWidth, ctx)
		}
	}

	writeAutoFixedItems(&buf, results, terminalWidth)
	writeResolutionSummary(&buf, results, staleCASResult, terminalWidth)
	writeAuditEventBufferStatus(&buf, bufferCount, bufferSummary)

	// Validation run issues: visible summary so users don't have to dig through verbose logs
	if runIssues != nil && (runIssues.ForceComplete || runIssues.WorkerStopTimedOut || runIssues.CacheSaveTimedOut) {
		writeValidationRunIssues(&buf, runIssues, terminalWidth)
	}

	// Stream buffered string directly to output writer without duplicate string-to-bytes buffer copies
	outWriter := logging.GetCommandOutputWriter(cli.CommandContextOr(cmd, nil))
	_, err := outWriter.Write([]byte(buf.String()))
	return err
}

// writeValidationRunIssues writes a prominent "Validation run issues" section so these are visible without digging through logs.
func writeValidationRunIssues(buf *strings.Builder, runIssues *ValidationRunIssues, terminalWidth int) {
	buf.WriteString("=== Validation run issues (check logs for details) ===\n")
	buf.WriteString(strutil.GlyphWarning + "  This run had issues that may affect results. Review logs if counts or cache seem wrong:\n\n")
	if runIssues.ForceComplete {
		buf.WriteString("  • Force-complete: queue was empty for 15s+ but some tasks were not accounted for. Results may be partial.\n")
	}
	if runIssues.WorkerStopTimedOut {
		buf.WriteString("  • Worker stop timeout: one or more workers did not stop in time; they may have been stuck.\n")
	}
	if runIssues.CacheSaveTimedOut {
		buf.WriteString("  • Cache save timeout: validation state cache may not have been saved. Next run may re-validate more objects.\n")
	}
	buf.WriteString("\n")
}

// writeUnprocessedAutofixBatches writes a Tier-1-style message when unprocessed AUTOFIX-*.json files exist.
// So "healthy" is not reported until batches are processed or removed.
func writeUnprocessedAutofixBatches(buf *strings.Builder, count int, terminalWidth int) {
	buf.WriteString("=== Unprocessed autofix batches (blocking) ===\n")
	fmt.Fprintf(buf, strutil.GlyphWarning+"  %d unprocessed batch file(s) under .zqk/autofix/ — fixes have not been applied.\n", count)
	buf.WriteString(paths.RewriteCanonicalCLIInvocations("   Run: zqk system auto-fix-batch --batch-file .zqk/autofix/<file> --project-root <root>\n"))
	buf.WriteString("   Or wait for the scheduler to process the batch job.\n\n")
}

const (
	roleSecurityEngineer        = "Security-Engineer"
	roleQAEngineer              = "QA-Engineer"
	roleTechnicalProgramManager = "technical-program-manager"
	dispatchAuto                = "auto"
	promptFormatAgentPrompt     = "agent-prompt"
	categoryPolicy              = "policy"
	categoryReference           = "reference"
	categoryIntegrity           = "integrity"
	categoryRegistration        = "registration"
	categoryCacheLag            = "CacheLag"
	categoryCacheCoherence      = "cache_coherence"
	categoryGhostRef            = "GhostRef"
)

func dispatchViolationsToInbox(projectRoot string, results []CheckResult, dispatchTo string) error {
	for _, res := range results {
		if len(res.Issues) == 0 {
			continue
		}
		// Determine recipient role
		role := dispatchTo
		if role == dispatchAuto || role == "" {
			role = determineRoleForViolation(res)
		}

		// Build Markdown body
		var sb strings.Builder
		sb.WriteString("# ZQK System Health Violation Alert\n\n")
		sb.WriteString("## Object Details\n")
		fmt.Fprintf(&sb, "- **Object ID**: `%s`\n", res.ObjectID)
		fmt.Fprintf(&sb, "- **Object Kind**: `%s`\n", res.ObjectKind)
		fmt.Fprintf(&sb, "- **File Path**: `%s`\n\n", res.FilePath)

		sb.WriteString("## Detected Violations\n")
		for idx, issue := range res.Issues {
			fmt.Fprintf(&sb, "### Violation %d [Tier %d] - Category: `%s`\n", idx+1, issue.Tier, issue.Category)
			fmt.Fprintf(&sb, "- **Message**: %s\n", issue.Message)
			fmt.Fprintf(&sb, "- **Auto-Fixable**: %t\n", issue.AutoFixable)
			if issue.FixCommand != "" {
				fmt.Fprintf(&sb, "- **Fix Command**: `%s`\n", issue.FixCommand)
			}
			sb.WriteString("\n")
		}
		sb.WriteString("---\n")
		sb.WriteString("Please remedy these compliance/health violations as soon as possible.\n")

		// Create delivery Prompt
		filename := fmt.Sprintf("violation_%s_%d.md", res.ObjectID, time.Now().UnixNano())
		destPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.InboxSubdir, role, filename)

		prompt := agentdelivery.Prompt{
			Markdown: []byte(sb.String()),
			Format:   promptFormatAgentPrompt,
			DestPath: destPath,
		}

		if err := fileutil.EnsureDir(filepath.Dir(destPath)); err != nil {
			return errfmt.Newf("failed to create directory for violation prompt").Wrap(err)
		}
		if err := fileutil.WriteSecureFile(destPath, prompt.Markdown); err != nil {
			return errfmt.Newf("failed to deliver violation prompt to %s", role).Wrap(err)
		}
	}
	return nil
}

func determineRoleForViolation(res CheckResult) string {
	// Rule-based routing to appropriate agent roles
	for _, issue := range res.Issues {
		if issue.Category == categoryPolicy || res.ObjectKind == objects.KindPolicy || res.ObjectKind == objects.KindRule {
			return roleSecurityEngineer
		}
		if issue.Category == categoryReference || res.ObjectKind == objects.KindTestCase {
			return roleQAEngineer
		}
	}
	return roleTechnicalProgramManager
}

func isStaticConfigKind(kind string) bool {
	switch kind {
	case "prompt_template", "sampler_profile", "test_command_rule", "kind_synonym",
		"auth_strategy", "bucketing_strategy", "namespace", "namespace_registry",
		"domain_registry", "vocabulary_scheme", "command_spec", "api_spec", "role",
		"policy", "rule", "metadata_package", "context_refresh_schedule":
		return true
	default:
		return false
	}
}

const preliminaryCASMessage = "preliminary status %q on CAS membrane (listable) — run `zqk object promote` or `zqk object park` before this object stays on CAS"

// systemCheckMayClaimPass is true only when the table banner and the process
// exit code both say the check is clean.
func systemCheckMayClaimPass(tierFilterActive, allViolationsResolved bool, verdict error) bool {
	return !tierFilterActive && allViolationsResolved && verdict == nil
}

func writeSystemCheckPassBanner(buf *strings.Builder, cmd *cobra.Command, results []CheckResult) {
	autoFixedCount := 0
	for _, result := range results {
		autoFixedCount += len(result.AutoFixed)
	}
	if checkFastModeEnabled(cmd) {
		buf.WriteString(checkFastPartialPassLine())
		return
	}
	if autoFixedCount > 0 {
		fmt.Fprintf(buf, "All violations resolved (public and internal). %d issue(s) were auto-fixed.\n\n", autoFixedCount)
		return
	}
	green := color.New(color.FgGreen).SprintFunc()
	bold := color.New(color.Bold).SprintFunc()
	fmt.Fprintf(buf, "%s %s\n\n", green(strutil.GlyphSuccess), bold(green("System check passed. No violations found (public and internal).")))
}

func preliminaryCASIssue(r CheckResult) (Issue, bool) {
	if r.Status == "" || r.ObjectKind == "" || isStaticConfigKind(r.ObjectKind) {
		return Issue{}, false
	}
	// The agent instruction lifecycle defines proposed with preliminary: false,
	// and proposed is reached from originated, after the CAS membrane. The
	// status-name fallback otherwise classifies every proposed status as
	// preliminary.
	if r.ObjectKind == objects.KindAgentInstruction && strings.EqualFold(strings.TrimSpace(r.Status), objects.ObjectStatusProposed) {
		return Issue{}, false
	}
	isPreliminary, err := objects.GetGlobalLifecycleLoader().IsPreliminaryStatusForKind(r.ObjectKind, r.Status)
	if err != nil {
		logging.LogSwallowedError(err)
	}
	if !isPreliminary {
		return Issue{}, false
	}
	return Issue{
		Category: categoryIntegrity,
		Message:  fmt.Sprintf(preliminaryCASMessage, r.Status),
		Tier:     1,
	}, true
}

// SystemCheckError is returned when system check completes but the system is not pristine.
// It implements interface{ ExitCode() int } to map violations to specific exit codes:
//
//	Exit Code 2: Layer 0 CAS & Integrity Blockers (registry, parse, membrane violations)
//	Exit Code 1: Layer 1 / Tier 1 Blocking Violations (preconditions, broken references, error status)
//	Exit Code 3: Non-blocking Warnings (Tier 2/3/4 issues)
//	Exit Code 4: System Run Issues (timeouts, force completion, unapplied autofix batches)
type SystemCheckError struct {
	ExitCodeVal   int
	Message       string
	Layer0Count   int
	Tier1Count    int
	WarningsCount int
}

func (e *SystemCheckError) Error() string {
	return e.Message
}

func (e *SystemCheckError) ExitCode() int {
	return e.ExitCodeVal
}

// IsAdvisoryExit reports true for warning-only exit code 3 outcomes so command
// metrics classify advisory warnings separately from real command failures.
func (e *SystemCheckError) IsAdvisoryExit() bool {
	return e != nil && e.ExitCodeVal == 3
}

// isCompletedSystemCheckError reports whether err is a finished-check verdict
// (Layer 0 / Tier 1 / warnings / run issues). Those must return to Cobra so
// ExitCode() is honored. They are not a stuck validator; logging them as
// "Validation stuck" and os.Exit(1) flattened overnight autofix into exit 1.
func isCompletedSystemCheckError(err error) bool {
	var sc *SystemCheckError
	return errors.As(err, &sc)
}

// SystemCheckOptions configures evaluation of check results.
type SystemCheckOptions struct {
	IgnoreWarnings bool
	FailLevel      string
}

func outputResultsOptions(outputCtx *OutputResultsContext) SystemCheckOptions {
	if outputCtx == nil {
		return SystemCheckOptions{}
	}
	return SystemCheckOptions{
		IgnoreWarnings: outputCtx.IgnoreWarnings,
		FailLevel:      outputCtx.FailLevel,
	}
}

type pristineTally struct {
	layer0Count    int
	tier1Count     int
	warningsCount  int
	errorStatusIDs []string
	warningIDs     []string
}

func tallyPristineResults(results []CheckResult) pristineTally {
	var tally pristineTally
	statusMemo := newKindStatusMemo()
	for _, r := range results {
		status := strings.ReplaceAll(strings.ToLower(r.Status), " ", "_")
		if status == "error" || status == "failed" {
			tally.tier1Count++
			if id := strings.TrimSpace(r.ObjectID); id != "" {
				tally.errorStatusIDs = append(tally.errorStatusIDs, id)
			}
		}

		if _, isPreliminary := statusMemo.preliminaryCASIssue(r); isPreliminary {
			tally.layer0Count++
		}

		autoFixedRemaining := len(r.AutoFixed)
		for _, issue := range r.Issues {
			if autoFixedRemaining > 0 && (issue.AutoFixable || autoFixedRemaining >= len(r.Issues)) {
				autoFixedRemaining--
				continue
			}
			switch {
			case issue.Category == categoryIntegrity || issue.Category == categoryRegistration:
				tally.layer0Count++
			case issue.Tier == 1:
				tally.tier1Count++
			case issue.Tier == 2:
				tally.warningsCount++
				if id := strings.TrimSpace(r.ObjectID); id != "" {
					tally.warningIDs = append(tally.warningIDs, id)
				}
			}
		}
	}
	return tally
}

func detectPristineRunIssues(runIssues *ValidationRunIssues, projectRoot string) (bool, string) {
	hasRunIssues := false
	runIssueMsg := ""
	if runIssues != nil {
		switch {
		case runIssues.ForceComplete:
			hasRunIssues = true
			runIssueMsg = "validation run was force-completed"
		case runIssues.WorkerStopTimedOut:
			hasRunIssues = true
			runIssueMsg = "validation worker stop timed out"
		case runIssues.CacheSaveTimedOut:
			hasRunIssues = true
			runIssueMsg = "validation cache save timed out"
		}
	}
	if unprocessedBatches := countUnprocessedAutofixBatches(projectRoot); unprocessedBatches > 0 {
		hasRunIssues = true
		runIssueMsg = fmt.Sprintf("%d unprocessed autofix batch(es) pending", unprocessedBatches)
	}
	return hasRunIssues, runIssueMsg
}

func shouldIgnorePristineWarnings(opts []SystemCheckOptions) bool {
	if len(opts) == 0 {
		return false
	}
	if opts[0].IgnoreWarnings {
		return true
	}
	fl := strings.ToLower(strings.TrimSpace(opts[0].FailLevel))
	return fl == "error" || fl == "blocking"
}

func evaluateSystemCheckPristine(results []CheckResult, runIssues *ValidationRunIssues, projectRoot string, opts ...SystemCheckOptions) error {
	tally := tallyPristineResults(results)
	hasRunIssues, runIssueMsg := detectPristineRunIssues(runIssues, projectRoot)

	if tally.layer0Count > 0 {
		return &SystemCheckError{
			ExitCodeVal:   2,
			Message:       fmt.Sprintf("system check failed with exit code 2: %d Layer 0 CAS & integrity blocker(s) found", tally.layer0Count),
			Layer0Count:   tally.layer0Count,
			Tier1Count:    tally.tier1Count,
			WarningsCount: tally.warningsCount,
		}
	}

	if tally.tier1Count > 0 {
		msg := fmt.Sprintf("system check failed with exit code 1: %d Tier 1 blocking violation(s) found", tally.tier1Count)
		if len(tally.errorStatusIDs) > 0 {
			msg += fmt.Sprintf("; error-status: %s", strings.Join(tally.errorStatusIDs, ", "))
		}
		return &SystemCheckError{
			ExitCodeVal:   1,
			Message:       msg,
			Layer0Count:   0,
			Tier1Count:    tally.tier1Count,
			WarningsCount: tally.warningsCount,
		}
	}

	if hasRunIssues {
		return &SystemCheckError{
			ExitCodeVal: 4,
			Message:     fmt.Sprintf("system check failed with exit code 4: %s", runIssueMsg),
		}
	}

	if tally.warningsCount > 0 && !shouldIgnorePristineWarnings(opts) {
		msg := fmt.Sprintf("system check failed with exit code 3: %d non-blocking warning(s) found", tally.warningsCount)
		if summary := formatUniqueWarningIDsSummary(tally.warningIDs, 10); summary != "" {
			msg += fmt.Sprintf(" [%s]", summary)
		}
		return &SystemCheckError{
			ExitCodeVal:   3,
			Message:       msg,
			WarningsCount: tally.warningsCount,
		}
	}

	return nil
}

func formatUniqueWarningIDsSummary(ids []string, limit int) string {
	if len(ids) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(ids))
	unique := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return ""
	}
	if limit > 0 && len(unique) > limit {
		return fmt.Sprintf("%s (+%d more)", strings.Join(unique[:limit], ", "), len(unique)-limit)
	}
	return strings.Join(unique, ", ")
}

func filterWarningsOnlyResults(results []CheckResult) []CheckResult {
	filtered := make([]CheckResult, 0)
	for _, r := range results {
		var warnIssues []Issue
		for _, iss := range r.Issues {
			if iss.Tier == 2 {
				warnIssues = append(warnIssues, iss)
			}
		}
		if len(warnIssues) == 0 {
			continue
		}
		cp := r
		cp.Issues = warnIssues
		cp.Status = "warning"
		filtered = append(filtered, cp)
	}
	return filtered
}

// EvaluateSystemCheckPristine evaluates check results against integrity and compliance gates,
// returning a SystemCheckError if thresholds are violated or nil if healthy.
func EvaluateSystemCheckPristine(results []CheckResult, runIssues *ValidationRunIssues, projectRoot string, opts ...SystemCheckOptions) error {
	return evaluateSystemCheckPristine(results, runIssues, projectRoot, opts...)
}

// writeLayeredSummary summarizes objects that are inside the CAS membrane:
// Layer 0: CAS & Integrity Blockers
// Layer 1: CAS objects needing fixes
// Layer 2: Active Priority Plans ready for execution
// Layer 3: Completed and successfully validated items

func writeIOResourceHygieneSummary(buf *strings.Builder, projectRoot string) {
	writeIOResourceHygieneSummaryWithContext(buf, context.Background(), projectRoot)
}

func writeIOResourceHygieneSummaryWithContext(buf *strings.Builder, ctx context.Context, projectRoot string) {
	if projectRoot == emptyValue {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ioTel, err := resourcehygiene.InspectIOResources(ctx, projectRoot)
	if err != nil || ioTel == nil {
		return
	}

	green := color.New(color.FgGreen).SprintFunc()
	yellow := color.New(color.FgYellow).SprintFunc()
	cyan := color.New(color.FgCyan).SprintFunc()

	fdStatus := green(strutil.GlyphSuccess + " healthy")
	if ioTel.MaxFileDescriptors > 0 && ioTel.OpenFileDescriptors > ioTel.MaxFileDescriptors*8/10 {
		fdStatus = yellow(strutil.GlyphWarning + " warning (>80% FD limit)")
	}
	fdVal := fmt.Sprintf("%d / %d", ioTel.OpenFileDescriptors, ioTel.MaxFileDescriptors)
	if ioTel.OpenFileDescriptors < 0 {
		fdVal = "unavailable"
	}

	storageVal := fmt.Sprintf("%d files (%s)", ioTel.TotalZqkFiles, diskusage.FormatBytes(ioTel.TotalZqkBytes))

	lockStatus := green(strutil.GlyphSuccess + " clean (0 stale)")
	if ioTel.StaleLocksCount > 0 {
		if ioTel.ForeignLocksCount > 0 {
			lockStatus = yellow(fmt.Sprintf(strutil.GlyphWarning+" attention (%d stale .lock files, %d foreign)", ioTel.StaleLocksCount, ioTel.ForeignLocksCount))
		} else {
			lockStatus = yellow(fmt.Sprintf(strutil.GlyphWarning+" attention (%d stale .lock files)", ioTel.StaleLocksCount))
		}
	}

	tempStatus := green(strutil.GlyphSuccess + " clean (0 orphaned)")
	if ioTel.OrphanedTempCount > 0 {
		tempStatus = yellow(fmt.Sprintf(strutil.GlyphWarning+" attention (%d orphaned .tmp files)", ioTel.OrphanedTempCount))
	}

	headers := []string{"METRIC", "VALUE", "STATUS"}
	rows := [][]string{
		{"Open File Descriptors", fdVal, fdStatus},
		{".zqk Storage Volume", storageVal, cyan(strutil.GlyphSuccess + " tracked")},
		{"Stale Lock Files", fmt.Sprintf("%d", ioTel.StaleLocksCount), lockStatus},
		{"Orphaned Temp Files", fmt.Sprintf("%d", ioTel.OrphanedTempCount), tempStatus},
	}
	buf.WriteString(renderTableWithTitle("Layer 4: I/O Resource Hygiene & Storage Telemetry", headers, rows))
	buf.WriteString("\n")
}

func writeRemedySummary(buf *strings.Builder, cmd *cobra.Command, projectRoot string, results []CheckResult) {
	writeRemedySummaryWithContext(buf, commandContextOrBackground(cmd), cmd, projectRoot, results)
}

func writeRemedySummaryWithContext(buf *strings.Builder, ctx context.Context, cmd *cobra.Command, projectRoot string, results []CheckResult) {
	if projectRoot == emptyValue || cmd == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	engine := pkgsystem.NewDiagnosticsRemedyEngine(projectRoot)
	engine.PolicySeeder = func(root string) (int, error) {
		return SeedDefaultPolicyPack(root, nil)
	}
	engine.PersonaSeeder = func(root string) (int, error) {
		return SeedDefaultAgentSeatingPack(root, nil)
	}

	plans, err := engine.Diagnose(ctx, results)
	if err != nil || len(plans) == 0 {
		return
	}

	autoRemedy := checkBoolFlag(cmd, "auto-remedy")
	if autoRemedy {
		report, err := engine.Apply(ctx, plans)
		if err == nil && report != nil && report.TotalApplied > 0 {
			green := color.New(color.FgGreen).SprintFunc()
			bold := color.New(color.Bold).SprintFunc()
			fmt.Fprintf(buf, "%s %s\n", green(strutil.GlyphSuccess), bold(fmt.Sprintf("Auto-Remedy applied %d of %d fixes:", report.TotalApplied, report.TotalDiagnosed)))
			for _, o := range report.Outcomes {
				if o.Applied {
					fmt.Fprintf(buf, "  • %s: %s\n", o.Plan.Title, o.Detail)
				}
			}
			buf.WriteString("\n")
		}
	} else {
		var actionablePlans []pkgsystem.RemedyPlan
		for _, p := range plans {
			if p.ActionType == pkgsystem.ActionRemoveFile || p.ActionType == pkgsystem.ActionSeed || p.ActionType == pkgsystem.ActionReconcileWAL || p.Command != "" {
				actionablePlans = append(actionablePlans, p)
			}
		}
		if len(actionablePlans) > 0 {
			yellow := color.New(color.FgYellow).SprintFunc()
			fmt.Fprintf(buf, "%s Deterministic Remedy Recipes (Run with %s to apply safe fixes):\n", yellow("⚡"), yellow("--auto-remedy"))
			for _, p := range actionablePlans {
				if p.Command != "" {
					fmt.Fprintf(buf, "  • %s: %s\n    Command: %s\n", p.Title, p.Description, p.Command)
				} else {
					fmt.Fprintf(buf, "  • %s: %s\n", p.Title, p.Description)
				}
			}
			buf.WriteString("\n")
		}
	}
}

// applyAutoRemedyWALReconciliation runs the audited WAL reconciliation remedy for any
// eligible Lifecycle WAL mismatch issues in results when --auto-remedy is enabled.
// For each reconciled object, it strips the resolved WAL mismatch issue in-place and
// records the audited reconciliation detail in AutoFixed so callers (table, JSON, cache,
// and pristine verdict) observe the post-reconciliation state immediately.
func applyAutoRemedyWALReconciliation(projectRoot string, results []CheckResult) int {
	if projectRoot == emptyValue || len(results) == 0 {
		return 0
	}

	var mismatchResults []CheckResult
	for _, cr := range results {
		for _, iss := range cr.Issues {
			if iss.Category == "integrity" && strings.Contains(iss.Message, lifecycle.WALMismatchMessagePrefix) {
				mismatchResults = append(mismatchResults, cr)
				break
			}
		}
	}
	if len(mismatchResults) == 0 {
		return 0
	}

	engine := pkgsystem.NewDiagnosticsRemedyEngine(projectRoot)
	plans, err := engine.Diagnose(context.Background(), mismatchResults)
	if err != nil || len(plans) == 0 {
		return 0
	}

	var walPlans []pkgsystem.RemedyPlan
	for _, p := range plans {
		if p.ActionType == pkgsystem.ActionReconcileWAL {
			walPlans = append(walPlans, p)
		}
	}
	if len(walPlans) == 0 {
		return 0
	}

	report, err := engine.Apply(context.Background(), walPlans)
	if err != nil || report == nil || report.TotalApplied == 0 {
		return 0
	}

	appliedByID := make(map[string]string, report.TotalApplied)
	for _, o := range report.Outcomes {
		if o.Applied && o.Plan.ActionType == pkgsystem.ActionReconcileWAL {
			appliedByID[o.Plan.Target] = o.Detail
		}
	}

	reconciled := 0
	for i := 0; i < len(results); i++ {
		cr := results[i]
		detail, ok := appliedByID[cr.ObjectID]
		if !ok {
			continue
		}
		filtered := make([]Issue, 0, len(cr.Issues))
		for _, iss := range cr.Issues {
			if iss.Category == "integrity" && strings.Contains(iss.Message, lifecycle.WALMismatchMessagePrefix) {
				continue
			}
			filtered = append(filtered, iss)
		}
		cr.Issues = filtered
		cr.AutoFixed = append(cr.AutoFixed, "Reconciled lifecycle WAL: "+detail)
		results[i] = cr
		reconciled++
	}
	return reconciled
}
