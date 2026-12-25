package system

import (
	"bytes"
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const (
	autoFixTraceStatusFixedPersisted  = "fixed_persisted"
	autoFixTraceStatusFixedNotPersist = "fixed_not_persisted"
	autoFixTraceStatusChunkRolledBack = "failed_chunk_rollback"
	autoFixTracePersistenceCommitted  = "object_update_committed"
	autoFixTracePersistenceAborted    = "object_update_aborted"
	autoFixTracePersistenceRolledBack = "rolled_back"

	// Pipeline stage Outcome keys (autofix_batch); stable across DECIDE/COMMIT observability.
	autofixOutcomeKeyIngestCount     = "ingest_count"
	autofixOutcomeKeyNormalizedCount = "normalized_count"
	autofixOutcomeKeyCommitResult    = "commit_result"
	autofixOutcomeKeyCommitSuccess   = "commit_success"
	autofixOutcomeKeyFinalizeCount   = "finalize_count"
	// Audit metadata keys (batch completion event); not ontology field keys.
	autofixAuditMetadataKeyErrorCount   = "error_count"
	autofixAuditMetadataKeySampleErrors = "sample_errors"

	autoFixBatchFilePrefix            = "AUTOFIX-"
	autoFixBatchFileSuffix            = ".json"
	autoFixBatchFixedPrefix           = "FIXED_"
	autoFixBatchDonePrefix            = "PROCESSED_"
	autoFixBatchTargetKind            = "auto_fix_batch"
	autoFixSeverityLow                = "low"
	autoFixSeverityMedium             = "medium"
	autoFixEventTypeSystem            = "system_config_change"
	autoFixStageKind                  = "autofix_batch"
	autoFixStageIngest                = "INGEST"
	autoFixStageNormalize             = "NORMALIZE"
	autoFixStageCommit                = "COMMIT"
	autoFixStageFinalize              = "FINALIZE"
	autoFixSourceCLI                  = "cli"
	autoFixStatusProcessing           = "processing"
	autoFixStatusCompleted            = "completed"
	autoFixStatusCompletedErr         = "completed_with_errors"
	autoFixEventStart                 = "start"
	autoFixEventProgress              = "progress"
	autoFixEventComplete              = "complete"
	autoFixEventCompleteErr           = "complete_with_errors"
	autoFixEventBatchStart            = "batch_start"
	autoFixEventBatchProgress         = "batch_progress"
	autoFixEventBatchComplete         = "batch_complete"
	autoFixFieldEvent                 = "event"
	autoFixFieldBatchID               = "batch_id"
	autoFixFieldTotalIssues           = "total_issues"
	autoFixMetricsOp                  = "auto_fix_batch"
	autoFixFieldTotal                 = "total"
	autoFixTagSystem                  = "system"
	autoFixTagAutoFix                 = "auto_fix"
	autoFixTagBatchProcessing         = "batch_processing"
	autoFixTagHasErrors               = "has_errors"
	autoFixMetricTypeSystem           = "system"
	autoFixMetricSource               = "auto_fix_batch"
	autoFixCreatedBySystem            = pkgctx.SystemAccountID
	autoFixMetricStatusImplemented    = "implemented"
	autoFixTraceStatusFixedPrepared   = "fixed_prepared"
	autoFixTraceStatusSkippedNoChange = "skipped_no_change"
	autoFixProcessingLockFile         = "autofix-processing.lock"
	autoFixBatchInitialIssuesCapacity = 64
)

var (
	autoFixGlossarySpecsDir  = paths.ProcessInternalObjectSpecsDir
	autoFixGlossaryLifeDir   = paths.ProcessInternalLifecyclesDir
	autoFixGlossaryConfigDir = paths.ProcessInternalConfigsDir

	autofixStorageFactoryProvider = storage.NewStorageFactory
	autofixTxWrapperProvider      = storage.NewTransactionalStorageWrapper
)

func newAutofixStorageProvider(ctx stdcontext.Context, projectRoot string) (storage.ObjectStorageProvider, error) {
	sf, err := autofixStorageFactoryProvider(ctx, projectRoot)
	if err != nil {
		return nil, err
	}
	if sf == nil {
		return nil, errfmt.Errorf("storage factory is nil")
	}
	sp := sf.GetStorage()
	if sp == nil {
		return nil, errfmt.Errorf("storage provider is nil")
	}
	return sp, nil
}

func shutdownAutofixFileStorage(sp storage.ObjectStorageProvider) {
	if fos, ok := sp.(*storage.FileObjectStorage); ok {
		logging.LogSwallowedError(fos.Shutdown(stdcontext.Background()))
	}
}

// NewAutoFixProcessPendingCmd creates the auto-fix-process-pending command (process all AUTOFIX-*.json in .zqk/autofix/).
// Structure and help from .zqk/cli/specs/system/auto_fix_process_pending_command.yaml (generate-command-builders).
func NewAutoFixProcessPendingCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemAutoFixProcessPendingCommandBuilder()
	cmd.Hidden = true
	cmd.RunE = runAutoFixProcessPending

	if cmd.Flags().Lookup("project-root") == nil {
		cmd.Flags().String("project-root", "", "Project root directory")
	}
	if cmd.Flags().Lookup("sync-glossary") == nil {
		cmd.Flags().Bool("sync-glossary", false, "Scan for missing glossary terms after processing")
	}
	if cmd.Flags().Lookup("sync-glossary-apply") == nil {
		cmd.Flags().Bool("sync-glossary-apply", false, "Create missing glossary terms inferred from specs")
	}

	return cmd
}

// runAutoFixProcessPending discovers all AUTOFIX-*.json under .zqk/autofix/ and processes each with the batch processor.
func runAutoFixProcessPending(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	projectRoot := ProjectRootOrResolve(flags.String(cmd, "project-root"))
	syncGlossary := flags.Bool(cmd, "sync-glossary")
	syncGlossaryApply := flags.Bool(cmd, "sync-glossary-apply")
	if err := flags.Err(); err != nil {
		return err
	}
	if projectRoot == emptyValue {
		return errfmt.Errorf("--project-root is required when not run from a project directory")
	}

	autofixDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.AutofixDir)
	entries, err := fileutil.ReadDir(autofixDir)
	if err != nil {
		if fileutil.IsNotExist(err) {
			// No autofix dir, nothing to do; still allow glossary maintenance if requested.
			if syncGlossary {
				return runGlossaryMaintenanceAfterAutofix(cmd, projectRoot, nil, syncGlossaryApply)
			}
			return nil
		}
		return errfmt.Newf("failed to read autofix directory").Wrap(err)
	}

	var batchFiles []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, autoFixBatchFilePrefix) && strings.HasSuffix(name, autoFixBatchFileSuffix) {
			batchFiles = append(batchFiles, filepath.Join(autofixDir, name))
		}
	}
	if len(batchFiles) == 0 {
		return nil
	}

	ctx, err := getAutofixCLIContext(cmd, projectRoot)
	if err != nil {
		return err
	}
	logger := logging.GetLoggerFromProfile(ctx.Profile)
	logging.Fluent(logger).Info("Processing pending autofix batches").
		Int("file_count", len(batchFiles)).
		Log()

	chunkSize := DefaultAutofixTransactionalChunkSize
	if envChunk := config.MaintenanceAutofixBatchChunkSize().OrDefault(50); envChunk > 0 {
		chunkSize = envChunk
	}

	// Create ONE storage factory shared across all batch files.
	// Previously each ProcessBatch + FINALIZE stage + createBatchAuditEvent each called
	// NewStorageFactory, which calls NewFileObjectStorage (spec loader EnsureReady + loaders)
	// per invocation. With N batch files that was ~2N synchronous inits on the critical path.
	// Sharing a single provider reduces this to exactly 1 init regardless of file count.
	stdctx := pkgctx.NewSystemContext()
	sharedProvider, sfErr := newAutofixStorageProvider(stdctx, projectRoot)
	if sfErr == nil {
		defer shutdownAutofixFileStorage(sharedProvider)
	} else {
		sharedProvider = nil
		logging.Fluent(logger).Warn("Shared storage factory init failed; each batch will create its own provider").
			WithError(sfErr).
			Log()
	}

	processor := NewAutoFixBatchProcessor(projectRoot, logger, sharedProvider)
	processed := 0
	for _, batchFile := range batchFiles {
		openFDs, maxFDs, fdErr := resourcehygiene.GetProcessFDUsage()
		if fdErr == nil && maxFDs > 0 && openFDs > int(float64(maxFDs)*0.70) {
			logging.Fluent(logger).Warn("Autofix batch processing paused due to high FD usage").
				Int("open_fds", openFDs).
				Int("max_fds", maxFDs).
				Log()
			time.Sleep(200 * time.Millisecond)
		}
		if err := processOneBatchFile(cmd, batchFile, projectRoot, ctx, processor, chunkSize); err != nil {
			logging.Fluent(logger).Warn("Failed to process autofix batch file").
				File(batchFile).
				WithError(err).
				Log()
			continue
		}
		processed++
	}
	logging.NewEvent("Auto-fix process-pending completed").
		Processed(processed).
		Int("total_files", len(batchFiles)).
		Info(logger)

	if syncGlossary {
		return runGlossaryMaintenanceAfterAutofix(cmd, projectRoot, sharedProvider, syncGlossaryApply)
	}
	return nil
}

func runGlossaryMaintenanceAfterAutofix(cmd *cobra.Command, projectRoot string, sharedProvider storage.ObjectStorageProvider, apply bool) error {
	_, logger := resolveCommandLogger(cmd, systemProfileHuman)

	specsDir := filepath.Join(projectRoot, autoFixGlossarySpecsDir)
	lifecyclesDir := filepath.Join(projectRoot, autoFixGlossaryLifeDir)
	configsDir := filepath.Join(projectRoot, autoFixGlossaryConfigDir)

	commandSpecsDir := filepath.Join(projectRoot, paths.CLICommandSpecsDir)
	cands, err := collectGlossaryCandidates(projectRoot, specsDir, commandSpecsDir, lifecyclesDir, configsDir)
	if err != nil {
		return err
	}
	sp := sharedProvider
	if sp == nil {
		// Avoid reintroducing per-batch factory init churn: only init when missing.
		var sfErr error
		sp, sfErr = newAutofixStorageProvider(pkgctx.NewSystemContext(), projectRoot)
		if sfErr != nil {
			return errfmt.Newf("glossary sync: storage factory").Wrap(sfErr)
		}
	}
	titles, sourceKeys, err := loadGlossaryIngestDedupeIndex(sp, cmd)
	if err != nil {
		return err
	}
	missing := make([]glossaryCandidate, 0, len(cands))
	for _, c := range cands {
		if _, ok := titles[c.Title]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) == 0 {
		logging.Fluent(logger).Info("autofix: glossary sync found no missing terms").Log()
		return nil
	}
	logging.Fluent(logger).Info("autofix: glossary sync missing terms detected").
		Int("missing", len(missing)).
		Bool("apply", apply).
		Log()

	if !apply {
		return nil
	}

	// Safety cap: do not create an unbounded number of GLS rows from scheduler jobs.
	maxCreate := config.MaintenanceAutofixGlossaryMaxCreate().OrDefault(10)
	if maxCreate <= 0 {
		maxCreate = 25
	}
	if len(missing) > maxCreate {
		hint := paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"autofix: glossary sync skipped creating %d terms (cap %d). Set MAINTENANCE_AUTOFIX_GLOSSARY_MAX_CREATE to override, or run `zqk system sync-glossary-from-specs --apply --dry-run=false` manually",
			len(missing), maxCreate,
		))
		logging.Fluent(logger).Warn(hint).
			Int("missing", len(missing)).
			Int("max_create", maxCreate).
			Bool("skipped", true).
			Log()
		return nil
	}
	created := 0
	skipped := 0
	for _, c := range missing {
		didSkip, err := createGlossaryCandidate(cmd, sp, c, titles, sourceKeys)
		if err != nil {
			return err
		}
		if didSkip {
			skipped++
			continue
		}
		created++
	}
	logging.Fluent(logger).Info("autofix: glossary sync created missing terms").
		Int("created", created).
		Int("skipped_duplicate_ingest", skipped).
		Log()
	return nil
}

// processOneBatchFile reads, processes, and renames one AUTOFIX-*.json batch file.
// Uses the standardized pipeline (INGEST → NORMALIZE → COMMIT → FINALIZE) per docs/architecture/data-pipeline-lifecycle.md.
func processOneBatchFile(cmd *cobra.Command, batchFile, projectRoot string, ctx *cli.Context, processor *AutoFixBatchProcessor, chunkSize int) error {
	return runOneBatchViaPipeline(ctx, cmd, batchFile, projectRoot, processor, chunkSize)
}

// runOneBatchViaPipeline runs one autofix batch through the canonical pipeline stages (INGEST → NORMALIZE → COMMIT → FINALIZE).
// Per-stage outcomes are recorded in pipeline context and via MetricsSink for observability.
// processor may be nil; when nil a fresh processor (and storage factory) is created for this batch only.
func runOneBatchViaPipeline(ctx *cli.Context, cmd *cobra.Command, batchFile, projectRoot string, processor *AutoFixBatchProcessor, chunkSize int) error {
	logger := logging.GetLoggerFromProfile(ctx.Profile)
	processingLock, acquired, err := tryAcquireAutoFixProcessingLock(projectRoot)
	if err != nil {
		return err
	}
	if !acquired {
		logging.Fluent(logger).Info("Another auto-fix processor owns the batch lock; leaving file pending").
			File(batchFile).
			Log()
		return nil
	}
	defer func() {
		if closeErr := processingLock.Close(); closeErr != nil {
			logging.Fluent(logger).Warn("Failed to close auto-fix processing lock").
				WithError(closeErr).
				Log()
		}
	}()
	if processor == nil {
		processor = NewAutoFixBatchProcessor(projectRoot, logger, nil)
	}
	receivedAt := time.Now()
	pl := buildAutoFixBatchPipeline(ctx, cmd, batchFile, projectRoot, processor, chunkSize, logger, receivedAt)

	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}
	if _, err := pl.Run(pctx, batchFile); err != nil {
		return err
	}
	resultVal := pctx.Outcome[autofixOutcomeKeyCommitResult]
	if result, ok := resultVal.(*ProcessBatchResult); ok && result != nil && result.Failed > 0 {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn(fmt.Sprintf("batch completed with failures (failed: %d, fixed: %d)", result.Failed, result.Fixed)).
			Log()
		// We do not return an error here because the batch file is renamed,
		// and retrying the command would fail with 'no such file or directory'.
	}
	return nil
}

func buildAutoFixBatchPipeline(
	ctx *cli.Context,
	cmd *cobra.Command,
	batchFile, projectRoot string,
	processor *AutoFixBatchProcessor,
	chunkSize int,
	logger logging.Logger,
	receivedAt time.Time,
) *pipeline.Pipeline {
	basename := filepath.Base(batchFile)
	return pipeline.NewBuilder(autoFixStageKind, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage(autoFixStageIngest, func(pctx *pipeline.Context, payload any) (any, error) {
			return runAutoFixIngestStage(projectRoot, basename, receivedAt, pctx, payload)
		}).
		AddStage(autoFixStageNormalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return runAutoFixNormalizeStage(logger, batchFile, pctx, payload)
		}).
		AddStage(autoFixStageCommit, func(pctx *pipeline.Context, payload any) (any, error) {
			return runAutoFixCommitStage(ctx, cmd, processor, chunkSize, pctx, payload)
		}).
		AddStage(autoFixStageFinalize, func(pctx *pipeline.Context, payload any) (any, error) {
			return runAutoFixFinalizeStage(batchFile, projectRoot, processor, logger, receivedAt, pctx, payload)
		}).
		Build()
}

func runAutoFixIngestStage(projectRoot, basename string, receivedAt time.Time, pctx *pipeline.Context, payload any) (any, error) {
	path, ok := payload.(string)
	if !ok {
		return nil, errfmt.Errorf("INGEST expected string path, got %T", payload)
	}
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if pctx.Outcome == nil {
		pctx.Outcome = make(map[string]any)
	}
	pctx.Outcome[autofixOutcomeKeyIngestCount] = 1
	env := &pipeline.Envelope{
		TraceID:        basename,
		Source:         autoFixSourceCLI,
		ReceivedAt:     receivedAt,
		IdempotencyKey: "autofix_batch:" + projectRoot + ":" + basename,
		PartitionKey:   projectRoot,
		Payload:        raw,
	}
	pctx.IdempotencyKey = env.IdempotencyKey
	pctx.PartitionKey = env.PartitionKey
	return env, nil
}

func runAutoFixNormalizeStage(logger logging.Logger, batchFile string, pctx *pipeline.Context, payload any) (any, error) {
	env, ok := nildecode.DecodeNonNilPayload[*pipeline.Envelope](payload)
	if !ok {
		return nil, errfmt.Errorf("NORMALIZE expected Envelope, got %T", payload)
	}
	raw, ok := env.Payload.([]byte)
	if !ok {
		return nil, errfmt.Errorf("NORMALIZE expected []byte payload, got %T", env.Payload)
	}
	batch, trailingData, err := decodeAutoFixBatch(raw)
	if err != nil {
		return nil, err
	}
	if trailingData {
		logging.Fluent(logger).Warn("Recovered auto-fix batch with trailing data from a concurrent write").
			File(batchFile).
			Log()
	}
	if pctx.Outcome != nil {
		pctx.Outcome[autofixOutcomeKeyNormalizedCount] = 1
	}
	batch.Status = autoFixStatusProcessing
	batch.Progress.LastUpdate = time.Now()
	env.Payload = &batch
	emitBatchStartEvent(batch.BatchID, batch.Progress.Total)
	return env, nil
}

func runAutoFixCommitStage(ctx *cli.Context, cmd *cobra.Command, processor *AutoFixBatchProcessor, chunkSize int, pctx *pipeline.Context, payload any) (any, error) {
	env, ok := nildecode.DecodeNonNilPayload[*pipeline.Envelope](payload)
	if !ok {
		return nil, errfmt.Errorf("COMMIT expected Envelope, got %T", payload)
	}
	batch, ok := nildecode.DecodeNonNilPayload[*AutoFixBatch](env.Payload)
	if !ok {
		return nil, errfmt.Errorf("COMMIT expected *AutoFixBatch payload, got %T", env.Payload)
	}
	result := processor.ProcessBatch(ctx, cmd, batch, batch.BatchID, chunkSize)
	if pctx.Outcome == nil {
		pctx.Outcome = make(map[string]any)
	}
	pctx.Outcome[autofixOutcomeKeyCommitResult] = result
	pctx.Outcome[autofixOutcomeKeyCommitSuccess] = result.Failed == 0
	return env, nil
}

func runAutoFixFinalizeStage(batchFile, projectRoot string, processor *AutoFixBatchProcessor, logger logging.Logger, receivedAt time.Time, pctx *pipeline.Context, payload any) (any, error) {
	env, ok := nildecode.DecodeNonNilPayload[*pipeline.Envelope](payload)
	if !ok {
		return nil, errfmt.Errorf("FINALIZE expected Envelope, got %T", payload)
	}
	batch, ok := nildecode.DecodeNonNilPayload[*AutoFixBatch](env.Payload)
	if !ok {
		return payload, nil
	}
	result, _ := pctx.Outcome[autofixOutcomeKeyCommitResult].(*ProcessBatchResult)
	if result != nil {
		batch.Status = autoFixStatusCompleted
		if result.Failed > 0 {
			batch.Status = autoFixStatusCompletedErr
		}
		batch.Progress = result.Progress
		batch.Progress.LastUpdate = time.Now()
		batch.Trace = result.Trace
	}
	if updatedBatchData, err := json.MarshalIndent(batch, "", "  "); err == nil {
		if writeErr := fileutil.WriteStandardFile(batchFile, updatedBatchData); writeErr != nil {
			logging.LogSwallowedError(writeErr)
		}
	}
	if result != nil {
		recordAutoFixBatchResult(projectRoot, batch, processor, result, time.Since(receivedAt), logger)
	}
	if pctx.Outcome != nil {
		pctx.Outcome[autofixOutcomeKeyFinalizeCount] = 1
	}
	logging.LogSwallowedError(renameBatchFileAfterProcessing(batchFile, result == nil || result.Failed == 0))
	return payload, nil
}

func recordAutoFixBatchResult(projectRoot string, batch *AutoFixBatch, processor *AutoFixBatchProcessor, result *ProcessBatchResult, duration time.Duration, logger logging.Logger) {
	logging.NewEvent("Auto-fix batch completed").
		BatchID(batch.BatchID).
		Processed(result.Processed).
		Fixed(result.Fixed).
		Failed(result.Failed).
		Duration("duration", duration).
		Info(logger)
	emitBatchCompleteEvent(batch.BatchID, result, duration)

	stdctx := pkgctx.NewSystemContext()
	// Use the shared provider when available; only create a new factory as fallback
	// so FINALIZE does not add another expensive NewFileObjectStorage call per file.
	sp := processor.storageProvider
	localSp := false
	if sp == nil {
		if created, sfErr := newAutofixStorageProvider(stdctx, projectRoot); sfErr == nil {
			sp = created
			localSp = true
		}
	}
	if sp != nil {
		createBatchMetrics(stdctx, sp, batch.BatchID, result, duration)
	}
	createBatchAuditEvent(stdctx, projectRoot, batch.BatchID, result, duration, sp)
	if localSp && sp != nil {
		shutdownAutofixFileStorage(sp)
	}
}

func tryAcquireAutoFixProcessingLock(projectRoot string) (*storage.FileLock, bool, error) {
	lockPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.LockDir, autoFixProcessingLockFile)
	lock, err := storage.NewFileLock(lockPath)
	if err != nil {
		return nil, false, errfmt.Newf("failed to open auto-fix processing lock").Wrap(err)
	}
	acquired, err := lock.TryLock()
	if err != nil {
		logging.LogSwallowedError(lock.Close())
		return nil, false, errfmt.Newf("failed to acquire auto-fix processing lock").Wrap(err)
	}
	if !acquired {
		logging.LogSwallowedError(lock.Close())
		return nil, false, nil
	}
	return lock, true, nil
}

// ErrAutoFixLockBusy indicates another system check --auto-fix or autofix batch process holds the exclusive lock.
var ErrAutoFixLockBusy = errors.New("another system check --auto-fix (or autofix batch) is already running; wait for it to finish")

// acquireExclusiveAutoFixCheckLock fail-closes overlapping `system check --auto-fix` processes.
// Three concurrent checks (parent launchd) were observed at 227% CPU / 1000+ OS threads.
func acquireExclusiveAutoFixCheckLock(cmd *cobra.Command) (unlock func(), err error) {
	if cmd == nil {
		return nil, nil
	}
	var flags clipkg.FlagBag
	autoFix := cmd.Flags().Lookup("auto-fix") != nil && flags.Bool(cmd, "auto-fix")
	force := cmd.Flags().Lookup("force") != nil && flags.Bool(cmd, "force")
	if err := flags.Err(); err != nil {
		return nil, err
	}
	if !autoFix && !force {
		return nil, nil
	}
	projectRoot := ""
	if cliCtx := cli.GetContext(cmd); cliCtx != nil && cliCtx.ProjectRoot != emptyValue {
		projectRoot = cliCtx.ProjectRoot
	}
	projectRoot = ProjectRootOrResolve(projectRoot)
	lock, acquired, err := tryAcquireAutoFixProcessingLock(projectRoot)
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, ErrAutoFixLockBusy
	}
	return func() {
		logging.LogSwallowedError(lock.Close())
	}, nil
}

func decodeAutoFixBatch(raw []byte) (AutoFixBatch, bool, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var batch AutoFixBatch
	if err := decoder.Decode(&batch); err != nil {
		return AutoFixBatch{}, false, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); errors.Is(err, io.EOF) {
		return batch, false, nil
	}
	return batch, true, nil
}

// NewAutoFixBatchCmd creates the auto-fix-batch command
// This command processes a batch of auto-fixable issues submitted by the scheduler
func NewAutoFixBatchCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemAutoFixBatchCommandBuilder(), &cobra.Command{
		Use:    "auto-fix-batch",
		Short:  "Process a batch of auto-fixable issues (internal command, called by scheduler)",
		Hidden: true, // Hide from help - this is an internal command
		RunE:   runAutoFixBatch,
	})

	if cmd.Flags().Lookup("batch-file") == nil {
		cmd.Flags().String("batch-file", "", "Path to batch JSON file (required)")
	}
	if cmd.Flags().Lookup("project-root") == nil {
		cmd.Flags().String("project-root", "", "Project root directory (required)")
	}
	if cmd.Flags().Lookup("chunk-size") == nil {
		cmd.Flags().Int("chunk-size", 0, fmt.Sprintf("Number of issues per transactional chunk (0 = use default or %s env; default 20)", zqkenv.AutofixBatchChunkSize()))
	}

	return cmd
}

// runAutoFixBatch processes a batch of auto-fixable issues via the standardized pipeline
// (INGEST → NORMALIZE → COMMIT → FINALIZE). See docs/architecture/data-pipeline-lifecycle.md and data-pipeline-pilot-selection.md.
func runAutoFixBatch(cmd *cobra.Command, args []string) error {
	var flags clipkg.FlagBag
	batchFile := flags.String(cmd, "batch-file")
	projectRoot := flags.String(cmd, "project-root")
	chunkSize := flags.Int(cmd, "chunk-size")
	if err := flags.Err(); err != nil {
		return err
	}

	if batchFile == emptyValue {
		return errfmt.Errorf("--batch-file is required")
	}
	if projectRoot == emptyValue {
		return errfmt.Errorf("--project-root is required")
	}

	ctx, err := getAutofixCLIContext(cmd, projectRoot)
	if err != nil {
		return err
	}

	if chunkSize <= 0 {
		chunkSize = DefaultAutofixTransactionalChunkSize
		if envChunk := config.MaintenanceAutofixBatchChunkSize().OrDefault(50); envChunk > 0 {
			chunkSize = envChunk
		}
	}

	return runOneBatchViaPipeline(ctx, cmd, batchFile, projectRoot, nil, chunkSize)
}

// AutoFixBatchProcessor processes batches of auto-fixable issues
type AutoFixBatchProcessor struct {
	projectRoot     string
	logger          logging.Logger
	pl              *pipeline.Pipeline
	storageProvider storage.ObjectStorageProvider // shared provider; nil = create per-batch (expensive)
}

// DefaultAutofixTransactionalChunkSize is the number of issues applied in one transaction.
// Committing per chunk allows incremental progress: if a later chunk fails, earlier chunks are already committed.
const DefaultAutofixTransactionalChunkSize = 20

// NewAutoFixBatchProcessor creates a new batch processor.
// storageProvider is an optional pre-created provider shared across many batch files.
// Passing a non-nil provider avoids NewFileObjectStorage init (spec loading) on every batch,
// reducing per-file overhead from O(N×init_cost) to O(1×init_cost) for the caller's run.
func NewAutoFixBatchProcessor(projectRoot string, logger logging.Logger, storageProvider storage.ObjectStorageProvider) *AutoFixBatchProcessor {
	pl := pipeline.NewBuilder(autoFixStageKind, logger).
		WithMetricsConfig(pipeline.DefaultMetricsConfig(logger)).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage("process_chunks", func(pctx *pipeline.Context, payload any) (any, error) {
			fn, ok := payload.(func(*pipeline.Context) error)
			if !ok || fn == nil {
				return nil, errfmt.Errorf("unexpected payload type for autofix_batch pipeline")
			}
			return nil, fn(pctx)
		}).
		Build()

	return &AutoFixBatchProcessor{
		projectRoot:     projectRoot,
		logger:          logger,
		pl:              pl,
		storageProvider: storageProvider,
	}
}

// ProcessBatchResult represents the result of processing a batch
type ProcessBatchResult struct {
	Processed int
	Fixed     int
	Failed    int
	Skipped   int
	Progress  AutoFixBatchProgress
	Errors    []string
	Trace     []AutoFixIssueTrace
}

type autofixBatchState struct {
	stdctx            stdcontext.Context
	secCtx            *pkgctx.SecurityContext
	storageProvider   storage.ObjectStorageProvider
	hashRegistryCache *HashRegistryCacheType
	objectIDCache     *ObjectIDCache
	valCache          *validation.ValidationStateCache
	projectRoot       string
	logger            logging.Logger
}

type transactionalBatchStorage interface {
	storage.ObjectStorageProvider
	Commit(ctx stdcontext.Context) error
	Rollback(ctx stdcontext.Context) error
}

// ProcessBatch processes a batch of auto-fixable issues in optimally-sized transactional chunks.
// Each chunk is committed independently so partial progress is persisted even when some fixes fail or return empty.
// chunkSize is the number of issues per transaction (use DefaultAutofixTransactionalChunkSize or > 0).
func (abp *AutoFixBatchProcessor) ProcessBatch(ctx *cli.Context, cmd *cobra.Command, batch *AutoFixBatch, batchID string, chunkSize int) *ProcessBatchResult {
	issues := normalizeAutoFixBatchIssues(batch)
	result := &ProcessBatchResult{
		Progress: AutoFixBatchProgress{
			Total:      len(issues),
			LastUpdate: time.Now(),
		},
		Errors: []string{},
		Trace:  []AutoFixIssueTrace{},
	}

	stdctx := pkgctx.NewSystemContext()
	state, cleanup, ok := abp.initAutofixBatchState(stdctx, result, len(issues))
	if !ok {
		return result
	}
	if cleanup != nil {
		defer cleanup()
	}
	if chunkSize <= 0 {
		chunkSize = DefaultAutofixTransactionalChunkSize
	}

	pctx := &pipeline.Context{
		Ctx: pkgctx.NewSystemContext(),
		Outcome: map[string]any{
			objects.FieldKeyBatchID: batchID,
		},
	}

	work := func(_ *pipeline.Context) error {
		for chunkStart := 0; chunkStart < len(issues); chunkStart += chunkSize {
			if checkAutofixFDThrottle(result) {
				break
			}
			chunkEnd := min(chunkStart+chunkSize, len(issues))
			abp.processAutoFixChunk(ctx, cmd, state, batch, batchID, issues[chunkStart:chunkEnd], chunkStart, len(issues), result)
		}
		return nil
	}

	if _, runErr := abp.pl.Run(pctx, work); runErr != nil {
		logging.LogSwallowedError(runErr)
	}
	return result
}

func (abp *AutoFixBatchProcessor) initAutofixBatchState(stdctx stdcontext.Context, result *ProcessBatchResult, issueCount int) (*autofixBatchState, func(), bool) {
	// Use the shared provider (set once by the caller for all batch files); fall back to
	// creating a new factory only when processing a standalone batch (e.g. runAutoFixBatch).
	var storageProvider storage.ObjectStorageProvider
	var cleanup func()
	if abp.storageProvider != nil {
		storageProvider = abp.storageProvider
	} else {
		var err error
		storageProvider, err = newAutofixStorageProvider(stdctx, abp.projectRoot)
		if err != nil {
			result.Failed = issueCount
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to create storage factory: %v", err))
			return nil, nil, false
		}
		cleanup = func() {
			shutdownAutofixFileStorage(storageProvider)
		}
	}

	valCache := validation.NewValidationStateCache(abp.projectRoot, 24*time.Hour)
	logging.LogSwallowedError(valCache.Load()) // best effort

	return &autofixBatchState{
		stdctx:          stdctx,
		secCtx:          pkgctx.NewSystemSecurityContext(),
		storageProvider: storageProvider,
		hashRegistryCache: &HashRegistryCacheType{
			cache: make(map[string]storage.HashRegistryProvider),
		},
		objectIDCache: GetGlobalObjectIDCache(),
		valCache:      valCache,
		projectRoot:   abp.projectRoot,
		logger:        abp.logger,
	}, cleanup, true
}

func checkAutofixFDThrottle(result *ProcessBatchResult) bool {
	openFDs, maxFDs, fdErr := resourcehygiene.GetProcessFDUsage()
	if fdErr != nil || maxFDs <= 0 || openFDs <= int(float64(maxFDs)*0.75) {
		return false
	}
	result.Errors = append(result.Errors, fmt.Sprintf("Autofix chunk processing throttled: FD usage %d/%d", openFDs, maxFDs))
	time.Sleep(150 * time.Millisecond)
	openFDs2, maxFDs2, fdErr2 := resourcehygiene.GetProcessFDUsage()
	if fdErr2 != nil {
		logging.LogSwallowedError(fdErr2)
		return false
	}
	if maxFDs2 > 0 && openFDs2 > int(float64(maxFDs2)*0.85) {
		result.Errors = append(result.Errors, fmt.Sprintf("Autofix chunk processing aborted: critical FD usage %d/%d", openFDs2, maxFDs2))
		return true
	}
	return false
}

func (abp *AutoFixBatchProcessor) processAutoFixChunk(
	ctx *cli.Context,
	cmd *cobra.Command,
	state *autofixBatchState,
	batch *AutoFixBatch,
	batchID string,
	chunk []AutoFixBatchIssue,
	chunkStart, totalIssues int,
	result *ProcessBatchResult,
) {
	chunkTx, txErr := autofixTxWrapperProvider(state.stdctx, state.storageProvider)
	if txErr != nil {
		for _, batchIssue := range chunk {
			result.Processed++
			result.Failed++
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to start transaction for %s: %v", batchIssue.ObjectID, txErr))
		}
		result.Progress.Processed = result.Processed
		result.Progress.LastUpdate = time.Now()
		return
	}

	objectOrder, issuesByObject, kindByObject := groupAutoFixChunkByObject(chunk)
	var chunkFixed, chunkSkipped, chunkFailed int
	for _, objectID := range objectOrder {
		objectIssues := issuesByObject[objectID]
		if len(objectIssues) == 0 {
			continue
		}
		fixed, skipped, failed := processAutoFixChunkObject(
			ctx, cmd, state, chunkTx, batch.BatchID, objectID, kindByObject[objectID], objectIssues, result,
		)
		chunkFixed += fixed
		chunkSkipped += skipped
		chunkFailed += failed
	}

	commitAutoFixChunk(state.stdctx, chunkTx, batch.BatchID, chunkStart, len(chunk), chunkFixed, chunkSkipped, chunkFailed, abp.logger, result)
	emitBatchProgressEvent(batchID, result.Processed, result.Fixed, result.Failed, totalIssues)
}

func groupAutoFixChunkByObject(chunk []AutoFixBatchIssue) ([]string, map[string][]AutoFixBatchIssue, map[string]string) {
	issuesByObject := make(map[string][]AutoFixBatchIssue, len(chunk))
	objectOrder := make([]string, 0, len(chunk))
	kindByObject := make(map[string]string, len(chunk))
	for _, batchIssue := range chunk {
		if _, exists := issuesByObject[batchIssue.ObjectID]; !exists {
			objectOrder = append(objectOrder, batchIssue.ObjectID)
			kindByObject[batchIssue.ObjectID] = batchIssue.ObjectKind
		}
		issuesByObject[batchIssue.ObjectID] = append(issuesByObject[batchIssue.ObjectID], batchIssue)
	}
	return objectOrder, issuesByObject, kindByObject
}

func processAutoFixChunkObject(
	ctx *cli.Context,
	cmd *cobra.Command,
	state *autofixBatchState,
	chunkTx storage.ObjectStorageProvider,
	batchID, objectID, kind string,
	objectIssues []AutoFixBatchIssue,
	result *ProcessBatchResult,
) (fixed, skipped, failed int) {
	first := objectIssues[0]
	filePath := first.FilePath
	if resolved, ok := resolveBatchIssueFilePath(state.storageProvider, first.ObjectID, first.ObjectKind, first.FilePath); ok {
		filePath = resolved
	}

	obj, readErr := chunkTx.Read(state.stdctx, state.secCtx, objectID)
	if readErr != nil {
		return handleAutoFixObjectReadErr(state, objectID, objectIssues, readErr, result)
	}

	liveIssues, staleIssues := filterStaleAutoFixBatchIssues(kind, obj, objectIssues)
	skipped += recordStaleAutoFixIssues(staleIssues, result)
	if len(liveIssues) == 0 {
		return fixed, skipped, failed
	}

	parsedObj := &parser.ParsedObject{ID: objectID, Kind: kind, Properties: obj}
	registry := getHashRegistryForFile(state.stdctx, filePath, kind, state.projectRoot, state.hashRegistryCache)
	fixCtx := initializeAutoFixContext(ctx, cmd, parsedObj, filePath, kind, state.hashRegistryCache, state.objectIDCache)
	specFixer := NewSpecBasedAutoFixer(ctx, state.logger)
	originalProps := make(map[string]any, len(parsedObj.Properties))
	maps.Copy(originalProps, parsedObj.Properties)

	objFixed, objSkipped, traceIndexes := applyAutoFixLiveIssues(
		fixCtx, parsedObj, liveIssues, registry, specFixer, chunkTx, batchID, state.logger, result,
	)
	fixed += objFixed
	skipped += objSkipped

	if !reflect.DeepEqual(originalProps, parsedObj.Properties) {
		persisted := applySpecFix(fixCtx, originalProps, parsedObj.Properties, chunkTx)
		updateAutoFixTracePersistence(result.Trace, traceIndexes, persisted)
	}
	return fixed, skipped, failed
}

func handleAutoFixObjectReadErr(state *autofixBatchState, objectID string, objectIssues []AutoFixBatchIssue, readErr error, result *ProcessBatchResult) (fixed, skipped, failed int) {
	for range objectIssues {
		result.Processed++
		result.Progress.Processed = result.Processed
		result.Progress.LastUpdate = time.Now()
	}
	if errors.Is(readErr, storage.ErrObjectNotFound) {
		skipped = len(objectIssues)
		result.Skipped += skipped
		result.Progress.Skipped = result.Skipped
		invalidateStaleCachesForMissingObject(state.objectIDCache, state.valCache, objectID)
		return 0, skipped, 0
	}
	failed = len(objectIssues)
	result.Failed += failed
	result.Errors = append(result.Errors, fmt.Sprintf("Failed to read object %s: %v", objectID, readErr))
	return 0, 0, failed
}

func recordStaleAutoFixIssues(staleIssues []AutoFixBatchIssue, result *ProcessBatchResult) int {
	for _, batchIssue := range staleIssues {
		result.Processed++
		result.Skipped++
		result.Progress.Processed = result.Processed
		result.Progress.Skipped = result.Skipped
		result.Progress.LastUpdate = time.Now()
		result.Trace = append(result.Trace, AutoFixIssueTrace{
			ObjectID:       batchIssue.ObjectID,
			ObjectKind:     batchIssue.ObjectKind,
			Category:       batchIssue.Issue.Category,
			Message:        batchIssue.Issue.Message,
			AutoFixable:    batchIssue.Issue.AutoFixable,
			Status:         autoFixTraceStatusSkippedNoChange,
			FixMessage:     "skipped: snapshotted issue no longer applies to live object",
			Persisted:      false,
			ProcessedAtUTC: time.Now().UTC(),
		})
	}
	return len(staleIssues)
}

func applyAutoFixLiveIssues(
	fixCtx *AutoFixContext,
	parsedObj *parser.ParsedObject,
	liveIssues []AutoFixBatchIssue,
	registry storage.HashRegistryProvider,
	specFixer *SpecBasedAutoFixer,
	chunkTx storage.ObjectStorageProvider,
	batchID string,
	logger logging.Logger,
	result *ProcessBatchResult,
) (fixed, skipped int, traceIndexes []int) {
	traceIndexes = make([]int, 0, len(liveIssues))
	for _, batchIssue := range liveIssues {
		result.Processed++
		result.Progress.Processed = result.Processed
		result.Progress.LastUpdate = time.Now()

		fixMsg := processIssueForAutoFix(fixCtx, batchIssue.Issue, registry, specFixer, chunkTx)
		if fixMsg != emptyValue {
			fixed++
			result.Fixed++
			result.Progress.Fixed = result.Fixed
			result.Trace = append(result.Trace, AutoFixIssueTrace{
				ObjectID:       batchIssue.ObjectID,
				ObjectKind:     batchIssue.ObjectKind,
				Category:       batchIssue.Issue.Category,
				Message:        batchIssue.Issue.Message,
				AutoFixable:    batchIssue.Issue.AutoFixable,
				Status:         autoFixTraceStatusFixedPrepared,
				FixMessage:     fixMsg,
				ProcessedAtUTC: time.Now().UTC(),
			})
			traceIndexes = append(traceIndexes, len(result.Trace)-1)
			logging.NewEvent("Fixed issue in batch").
				BatchID(batchID).
				String("object_id", batchIssue.ObjectID).
				String("message", fixMsg).
				Debug(logger)
			continue
		}
		skipped++
		result.Skipped++
		result.Progress.Skipped = result.Skipped
		result.Trace = append(result.Trace, AutoFixIssueTrace{
			ObjectID:       batchIssue.ObjectID,
			ObjectKind:     batchIssue.ObjectKind,
			Category:       batchIssue.Issue.Category,
			Message:        batchIssue.Issue.Message,
			AutoFixable:    batchIssue.Issue.AutoFixable,
			Status:         autoFixTraceStatusSkippedNoChange,
			Persisted:      false,
			ProcessedAtUTC: time.Now().UTC(),
		})
	}
	return fixed, skipped, traceIndexes
}

func updateAutoFixTracePersistence(trace []AutoFixIssueTrace, indexes []int, persisted bool) {
	for _, idx := range indexes {
		if idx < 0 || idx >= len(trace) {
			continue
		}
		if persisted {
			trace[idx].Status = autoFixTraceStatusFixedPersisted
			trace[idx].Persistence = autoFixTracePersistenceCommitted
			trace[idx].Persisted = true
		} else {
			trace[idx].Status = autoFixTraceStatusFixedNotPersist
			trace[idx].Persistence = autoFixTracePersistenceAborted
			trace[idx].Persisted = false
		}
	}
}

func commitAutoFixChunk(
	stdctx stdcontext.Context,
	chunkTx transactionalBatchStorage,
	batchID string,
	chunkStart, chunkLen, chunkFixed, chunkSkipped, chunkFailed int,
	logger logging.Logger,
	result *ProcessBatchResult,
) {
	if commitErr := chunkTx.Commit(stdctx); commitErr != nil {
		logging.LogSwallowedError(chunkTx.Rollback(stdctx))
		logging.NewEvent("Autofix chunk commit failed, chunk rolled back").
			BatchID(batchID).
			Int("chunk_start", chunkStart).
			Int("chunk_size", chunkLen).
			ChunkFixed(chunkFixed).
			Error(logger, commitErr)
		result.Fixed -= chunkFixed
		result.Progress.Fixed = result.Fixed
		result.Failed += chunkFixed
		result.Errors = append(result.Errors, fmt.Sprintf("Chunk commit failed (start=%d, size=%d): %v", chunkStart, chunkLen, commitErr))
		for i := range result.Trace {
			if result.Trace[i].Status == autoFixTraceStatusFixedPersisted {
				result.Trace[i].Status = autoFixTraceStatusChunkRolledBack
				result.Trace[i].Persisted = false
				result.Trace[i].Persistence = autoFixTracePersistenceRolledBack
				result.Trace[i].Error = commitErr.Error()
			}
		}
		return
	}
	if chunkSkipped > 0 || chunkFixed > 0 {
		msg := autofixChunkCommitLogMessage(chunkFixed, chunkSkipped)
		logging.NewEvent(msg).
			BatchID(batchID).
			ChunkFixed(chunkFixed).
			ChunkSkipped(chunkSkipped).
			ChunkFailed(chunkFailed).
			Info(logger)
	}
}

// autofixChunkCommitLogMessage returns the log message for a committed chunk so "skipped" is clearly distinguished from "fixed".
func autofixChunkCommitLogMessage(chunkFixed, chunkSkipped int) string {
	if chunkFixed == 0 && chunkSkipped > 0 {
		return "Autofix chunk committed (skipped = no fix applied: already fixed or not applicable)"
	}
	return "Autofix chunk committed"
}

// resolveBatchIssueFilePath returns a better file path for an object when the stored path is missing or stale.
// This uses storage's own resolution/index so we don't depend on stale cache entries in the batch file.
func resolveBatchIssueFilePath(storageProvider storage.ObjectStorageProvider, objectID, kind, storedPath string) (string, bool) {
	if storedPath != emptyValue {
		if _, err := fileutil.Stat(storedPath); err == nil {
			return storedPath, true
		}
	}
	if fileStorage, ok := storageProvider.(*storage.FileObjectStorage); ok {
		if p, err := fileStorage.GetFilePathForObject(objectID, kind); err == nil && p != emptyValue {
			return p, true
		}
	}
	return storedPath, false
}

func invalidateStaleCachesForMissingObject(objectIDCache *ObjectIDCache, valCache *validation.ValidationStateCache, objectID string) {
	if objectID == emptyValue {
		return
	}
	if objectIDCache != nil {
		objectIDCache.Invalidate(objectID)
	}
	if valCache != nil {
		valCache.Invalidate(objectID)
		logging.LogSwallowedError(valCache.Save()) // best effort persistence
	}
}

// normalizeAutoFixBatchIssues returns the flat list of issues to process.
// Supports both:
// - legacy batches with batch.Issues (one row per issue)
// - grouped batches with batch.Objects (one row per object with many issues)
func normalizeAutoFixBatchIssues(batch *AutoFixBatch) []AutoFixBatchIssue {
	if batch == nil {
		return nil
	}
	if len(batch.Issues) > 0 {
		return batch.Issues
	}
	if len(batch.Objects) == 0 {
		return nil
	}
	out := make([]AutoFixBatchIssue, 0, autoFixBatchInitialIssuesCapacity)
	for _, obj := range batch.Objects {
		for _, issue := range obj.Issues {
			out = append(out, AutoFixBatchIssue{
				ObjectID:   obj.ObjectID,
				ObjectKind: obj.ObjectKind,
				FilePath:   obj.FilePath,
				Issue:      issue,
			})
		}
	}
	return out
}

// emitBatchStartEvent emits an event when a batch starts processing
func emitBatchStartEvent(batchID string, totalIssues int) {
	coordinator := coordination.GetCoordinator()
	if coordinator == nil {
		return
	}

	eventCtx := coordination.NewEventContext(batchID, autoFixMetricsOp, autoFixEventStart).
		WithEventData(&coordination.EventData{
			LoggingFields: []coordination.LoggingField{
				{Key: autoFixFieldEvent, Value: "auto_fix_batch_start"},
				{Key: autoFixFieldBatchID, Value: batchID},
				{Key: autoFixFieldTotalIssues, Value: totalIssues},
			},
			AuditMetadata: map[string]any{
				objects.FieldKeyEventType: autoFixEventTypeSystem,
				objects.FieldKeyOperation: fmt.Sprintf("Auto-fix batch %s started processing %d issues", batchID, totalIssues),
				objects.FieldKeySeverity:  autoFixSeverityLow,
			},
			MetricsData: map[string]any{
				objects.FieldKeyOperation: autoFixMetricsOp,
				objects.FieldKeyEventType: autoFixEventBatchStart,
				objects.FieldKeyBatchID:   batchID,
				autoFixFieldTotalIssues:   totalIssues,
			},
		}).
		WithChannels(true, true, true, true) // All channels

	logging.LogSwallowedError(coordinator.Emit(pkgctx.NewSystemContext(), eventCtx)) // Async, best-effort
}

// emitBatchProgressEvent emits an event for batch progress updates
func emitBatchProgressEvent(batchID string, processed, fixed, failed, total int) {
	coordinator := coordination.GetCoordinator()
	if coordinator == nil {
		return
	}

	eventCtx := coordination.NewEventContext(batchID, autoFixMetricsOp, autoFixEventProgress).
		WithEventData(&coordination.EventData{
			LoggingFields: []coordination.LoggingField{
				{Key: autoFixFieldEvent, Value: "auto_fix_batch_progress"},
				{Key: autoFixFieldBatchID, Value: batchID},
				{Key: objects.FieldKeyProcessed, Value: processed},
				{Key: objects.FieldKeyFixed, Value: fixed},
				{Key: objects.FieldKeyFailed, Value: failed},
				{Key: autoFixFieldTotal, Value: total},
			},
			MetricsData: map[string]any{
				objects.FieldKeyOperation: autoFixMetricsOp,
				objects.FieldKeyEventType: autoFixEventBatchProgress,
				objects.FieldKeyBatchID:   batchID,
				objects.FieldKeyProcessed: processed,
				objects.FieldKeyFixed:     fixed,
				objects.FieldKeyFailed:    failed,
				autoFixFieldTotal:         total,
			},
		}).
		WithChannels(true, false, true, true) // Logging, metrics, operational (no audit for progress)

	logging.LogSwallowedError(coordinator.Emit(pkgctx.NewSystemContext(), eventCtx)) // Async, best-effort
}

// emitBatchCompleteEvent emits an event when a batch completes processing
func emitBatchCompleteEvent(batchID string, result *ProcessBatchResult, duration time.Duration) {
	coordinator := coordination.GetCoordinator()
	if coordinator == nil {
		return
	}

	status := autoFixEventComplete
	if result.Failed > 0 {
		status = autoFixEventCompleteErr
	}

	eventCtx := coordination.NewEventContext(batchID, autoFixMetricsOp, status).
		WithEventData(&coordination.EventData{
			LoggingFields: []coordination.LoggingField{
				{Key: autoFixFieldEvent, Value: "auto_fix_batch_complete"},
				{Key: autoFixFieldBatchID, Value: batchID},
				{Key: objects.FieldKeyProcessed, Value: result.Processed},
				{Key: objects.FieldKeyFixed, Value: result.Fixed},
				{Key: objects.FieldKeyFailed, Value: result.Failed},
				{Key: objects.FieldKeySkipped, Value: result.Skipped},
				{Key: objects.FieldKeyDurationSeconds, Value: duration.Seconds()},
			},
			AuditMetadata: map[string]any{
				objects.FieldKeyEventType: autoFixEventTypeSystem,
				objects.FieldKeyOperation: fmt.Sprintf("Auto-fix batch %s completed: %d processed, %d fixed, %d failed, %d skipped", batchID, result.Processed, result.Fixed, result.Failed, result.Skipped),
				objects.FieldKeySeverity:  autoFixSeverityLow,
			},
			MetricsData: map[string]any{
				objects.FieldKeyOperation:       autoFixMetricsOp,
				objects.FieldKeyEventType:       autoFixEventBatchComplete,
				objects.FieldKeyBatchID:         batchID,
				objects.FieldKeyProcessed:       result.Processed,
				objects.FieldKeyFixed:           result.Fixed,
				objects.FieldKeyFailed:          result.Failed,
				objects.FieldKeySkipped:         result.Skipped,
				objects.FieldKeyDurationSeconds: duration.Seconds(),
			},
		}).
		WithDuration(duration).
		WithChannels(true, true, true, true) // All channels

	logging.LogSwallowedError(coordinator.Emit(pkgctx.NewSystemContext(), eventCtx)) // Async, best-effort
}

// createBatchMetrics creates base_metric objects to capture batch processing statistics
func createBatchMetrics(ctx stdcontext.Context, storageProvider storage.ObjectStorageProvider, batchID string, result *ProcessBatchResult, duration time.Duration) {
	// Fire metric capture in background (async per POL-OBS-001)
	metricsrecording.DispatchAsyncAuditMetricsEvent(func(work func()) {
		goroutinelabels.NewGoroutine("auto_fix_batch_metrics", fmt.Sprintf("creating metrics for batch %s", batchID)).
			StartSimple(work)
	}, func() {
		now := time.Now().UTC()

		// Build tags
		tags := []string{
			autoFixTagSystem,
			autoFixTagAutoFix,
			autoFixTagBatchProcessing,
		}
		if result.Failed > 0 {
			tags = append(tags, autoFixTagHasErrors)
		}

		// Create base_metric object
		metricObj := map[string]any{
			objects.FieldKeyKind:            objects.KindBaseMetric,
			objects.FieldKeyTitle:           fmt.Sprintf("Auto-fix batch %s: %d processed, %d fixed", batchID, result.Processed, result.Fixed),
			objects.FieldKeyMetricType:      autoFixMetricTypeSystem,
			objects.FieldKeySource:          autoFixMetricSource,
			objects.FieldKeyTags:            tags,
			objects.FieldKeyCollectionCount: 1,
			objects.FieldKeyFirstSeen:       zqktime.FormatLayoutUTC(now, zqktime.LayoutObjectDateTimeZ),
			objects.FieldKeyLastSeen:        zqktime.FormatLayoutUTC(now, zqktime.LayoutObjectDateTimeZ),
			objects.FieldKeyCreatedAt:       zqktime.FormatLayoutUTC(now, zqktime.LayoutObjectDateTimeZ),
			objects.FieldKeyCreatedBy:       autoFixCreatedBySystem,
			objects.FieldKeyStatus:          autoFixMetricStatusImplemented,
			objects.FieldKeyNamespaceID:     validation.DefaultNamespaceKernel,
			objects.FieldKeyOriginProject:   validation.DefaultOriginProject,
			objects.FieldKeyOriginSystem:    validation.DefaultOriginSystem,
			objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,

			// Batch processing specific fields
			objects.FieldKeyBatchID:         batchID,
			objects.FieldKeyProcessed:       result.Processed,
			objects.FieldKeyFixed:           result.Fixed,
			objects.FieldKeyFailed:          result.Failed,
			objects.FieldKeySkipped:         result.Skipped,
			objects.FieldKeyDurationSeconds: duration.Seconds(),
			objects.FieldKeySuccessRate:     float64(result.Fixed) / float64(result.Processed) * 100.0,
		}

		secCtx := pkgctx.NewSystemSecurityContext()
		if err := storageProvider.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, metricObj); err != nil {
			// Log error but don't fail - metrics are non-critical
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Debug("Failed to create batch metric (non-critical)").
				BatchID(batchID).
				WithError(err).
				Log()
		}
	})
}

// createBatchAuditEvent creates an audit event capturing the results of the batch run.
// storageProvider may be non-nil (shared from caller) to avoid a redundant factory init;
// when nil the goroutine creates its own factory (standalone / fallback path).
func createBatchAuditEvent(ctx stdcontext.Context, projectRoot, batchID string, result *ProcessBatchResult, duration time.Duration, storageProvider storage.ObjectStorageProvider) {
	// Fire audit event creation in background (async per POL-OBS-001)
	metricsrecording.DispatchAsyncAuditMetricsEvent(func(work func()) {
		goroutinelabels.NewGoroutine("auto_fix_batch_audit", fmt.Sprintf("creating audit event for batch %s", batchID)).
			StartSimple(work)
	}, func() {
		sp := storageProvider
		if sp == nil {
			// Fallback: standalone caller (e.g. runAutoFixBatch without shared provider).
			created, sfErr := newAutofixStorageProvider(ctx, projectRoot)
			if sfErr != nil {
				return // Best effort
			}
			sp = created
		}
		storageProvider := sp

		operation := fmt.Sprintf("Auto-fix batch %s completed: %d processed, %d fixed, %d failed, %d skipped in %.2f seconds",
			batchID, result.Processed, result.Fixed, result.Failed, result.Skipped, duration.Seconds())

		severity := autoFixSeverityLow
		if result.Failed > 0 {
			severity = autoFixSeverityMedium
		}

		metadata := map[string]any{
			objects.FieldKeyBatchID:         batchID,
			objects.FieldKeyProcessed:       result.Processed,
			objects.FieldKeyFixed:           result.Fixed,
			objects.FieldKeyFailed:          result.Failed,
			objects.FieldKeySkipped:         result.Skipped,
			objects.FieldKeyDurationSeconds: duration.Seconds(),
			objects.FieldKeySuccessRate:     float64(result.Fixed) / float64(result.Processed) * 100.0,
		}

		if len(result.Errors) > 0 {
			metadata[autofixAuditMetadataKeyErrorCount] = len(result.Errors)
			// Include first few errors in metadata
			maxErrors := 5
			if len(result.Errors) < maxErrors {
				maxErrors = len(result.Errors)
			}
			metadata[autofixAuditMetadataKeySampleErrors] = result.Errors[:maxErrors]
		}

		secCtx := pkgctx.NewSystemSecurityContext()
		if err := storage.CreateAuditEventWithBuilder(pkgctx.WithPromoteOnCreate(ctx), projectRoot, secCtx, storageProvider, &storage.AuditEventOptions{
			EventType:  autoFixEventTypeSystem,
			Operation:  operation,
			Severity:   severity,
			TargetKind: autoFixBatchTargetKind,
			TargetID:   batchID,
			Metadata:   metadata,
		}); err != nil {
			// Log error but don't fail - audit events are best effort, async
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Debug("Failed to create batch audit event (non-critical)").
				BatchID(batchID).
				WithError(err).
				Log()
		}
	})
}

// renameBatchFileAfterProcessing renames a batch file to indicate processing status
// FIXED_ prefix for successful batches, PROCESSED_ for batches with errors
func renameBatchFileAfterProcessing(batchFile string, isSuccess bool) error {
	// Skip if file doesn't exist or already renamed
	if _, err := fileutil.Stat(batchFile); fileutil.IsNotExist(err) {
		return nil // File already gone, nothing to rename
	}

	dir := filepath.Dir(batchFile)
	baseName := filepath.Base(batchFile)

	// Skip if already renamed
	if strings.HasPrefix(baseName, autoFixBatchFixedPrefix) || strings.HasPrefix(baseName, autoFixBatchDonePrefix) {
		return nil // Already renamed
	}

	// Determine prefix based on success
	prefix := autoFixBatchDonePrefix
	if isSuccess {
		prefix = autoFixBatchFixedPrefix
	}

	// Create new filename
	newName := prefix + baseName
	newPath := filepath.Join(dir, newName)

	// Rename the file
	if err := fileutil.Rename(batchFile, newPath); err != nil {
		return errfmt.Newf("failed to rename batch file").Wrap(err)
	}

	return nil
}

func getAutofixCLIContext(cmd *cobra.Command, projectRoot string) (*cli.Context, error) {
	initCtx := &pkgctx.CliInitializationContext{ProjectRoot: projectRoot}
	ctx, err := cli.GetContextFromCommand(cmd, initCtx)
	if err != nil {
		return nil, errfmt.Newf("failed to get context").Wrap(err)
	}
	return ctx, nil
}
