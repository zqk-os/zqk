package scheduler

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/when"
)

// Default batch size and max batches when not set via job env (BATCH_SIZE, MAX_BATCHES).
// Batch size 5k allows 1k–5k+ deletes per batch with batched stream-deleted writes; 20 batches = 100k per kind per phase.
const (
	defaultRetentionToleranceBatchSize  = 5000
	defaultRetentionToleranceMaxBatches = 20
)

// retentionToleranceUnlimitedMaxBatches is used when MAX_BATCHES / --max-batches is -1 (unlimited batches).
// We avoid math.MaxInt in loops that multiply by batchSize (could overflow); callers should treat this
// sentinel as "no artificial batch cap" while still respecting ctx cancellation and natural termination.
const retentionToleranceUnlimitedMaxBatches = math.MaxInt32

// Bulk delete worker count for retention (BULK_DELETE_WORKERS env); cap to avoid excessive concurrency.
const (
	defaultBulkDeleteWorkers = 20
	maxBulkDeleteWorkers     = 64
)

// ErrObjectOverfill is returned when count exceeds max_count and all candidates are in protected (active-like) status.
// Human intervention is required to resolve (increase max_count, archive/complete objects, or add context).
var ErrObjectOverfill = errfmt.Errorf("object overfill: count exceeds max_count and all objects are in protected (active-like) status; human intervention required to resolve (increase max_count, archive/complete objects, or add context)")

// ProgressFunc is called to emit progress to the user (e.g. stderr). Optional; when set, the handler calls it at phase boundaries so the CLI can show updates instead of appearing to hang.
type ProgressFunc func(msg string)

// RetentionToleranceHandler applies configurable archive and cleanup tolerance per object kind.
// Config is loaded from YAML and merged with bucketing_strategy.retention_tolerance (strategy overrides).
// Strategy does not remove objects in active-like status (protect_statuses); if count cannot be reduced, returns ErrObjectOverfill.
type RetentionToleranceHandler struct {
	storage     storagepkg.ObjectStorageProvider
	projectRoot string
	logger      logging.Logger
	onProgress  ProgressFunc
}

// NewRetentionToleranceHandler creates a new retention tolerance handler.
// NewRetentionToleranceHandler creates a new retention tolerance handler
func NewRetentionToleranceHandler(storage storagepkg.ObjectStorageProvider, projectRoot string) RetentionToleranceHandlerInterface {
	if projectRoot == emptyValue {
		if fileStorage, ok := storage.(*storagepkg.FileObjectStorage); ok {
			projectRoot = fileStorage.GetProjectRoot()
		}
	}
	return &RetentionToleranceHandler{
		storage:     storage,
		projectRoot: projectRoot,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
}

// SetProgressFunc sets an optional callback so the handler can emit progress (e.g. to stderr). Call from CLI to avoid the command appearing to hang.
func (h *RetentionToleranceHandler) SetProgressFunc(fn ProgressFunc) {
	h.onProgress = fn
}

// getBatchConfig returns batch size and max batches from job env (BATCH_SIZE, MAX_BATCHES) or defaults.
func getBatchConfig(job *ScheduledJob) (batchSize, maxBatches int) {
	batchSize = defaultRetentionToleranceBatchSize
	maxBatches = defaultRetentionToleranceMaxBatches
	if scheduledJobEnvMissing(job) {
		return batchSize, maxBatches
	}
	if s, ok := job.EnvironmentVariables[EnvKeyBatchSize]; ok && s != emptyValue {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			batchSize = n
		}
	}
	if s, ok := job.EnvironmentVariables[EnvKeyMaxBatches]; ok && s != emptyValue {
		if n, err := strconv.Atoi(s); err == nil {
			switch {
			case n == -1:
				// Explicit "unlimited batches" (manual reset / catch-up). See OBJECT_COUNT_MANAGEMENT.md.
				maxBatches = retentionToleranceUnlimitedMaxBatches
			case n > 0:
				maxBatches = n
			}
		}
	}
	return batchSize, maxBatches
}

// getBulkDeleteWorkers returns bulk delete worker count from job env (BULK_DELETE_WORKERS) or default; capped at maxBulkDeleteWorkers.
func getBulkDeleteWorkers(job *ScheduledJob) int {
	w := defaultBulkDeleteWorkers
	if scheduledJobEnvMissing(job) {
		return w
	}
	if s, ok := job.EnvironmentVariables[EnvKeyBulkDeleteWorkers]; ok && s != emptyValue {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			w = n
			if w > maxBulkDeleteWorkers {
				w = maxBulkDeleteWorkers
			}
		}
	}
	return w
}

// retentionKindPriority returns a sort key so high-volume kinds are processed first (0 = audit_event, 1 = mcp_session, 2 = *_metric, 3 = other).
func retentionKindPriority(kind string) int {
	switch kind {
	case objects.KindAuditEvent:
		return 0
	case objects.KindMcpSession:
		return 1
	}
	if len(kind) > 7 && kind[len(kind)-7:] == "_metric" {
		return 2
	}
	return 3
}

// getKindFilter extracts optional kind filter from job env KINDS (comma-separated).
// Returns nil if no filter specified (process all configured kinds).
func getKindFilter(job *ScheduledJob) map[string]bool {
	if scheduledJobEnvMissing(job) {
		return nil
	}
	kindsStr, ok := job.EnvironmentVariables[EnvKeyKinds]
	if !ok || kindsStr == emptyValue {
		return nil
	}
	filter := make(map[string]bool)
	for k := range strings.SplitSeq(kindsStr, ",") {
		k = strings.TrimSpace(k)
		if k != emptyValue {
			filter[k] = true
		}
	}
	if len(filter) == 0 {
		return nil
	}
	return filter
}

// Execute loads retention tolerance (YAML + bucketing_strategy spec) and for each kind: archive then cleanup then enforce max_count.
// Only deletes objects whose status is not in protect_statuses (active-like). If over max_count and no deletable candidates, returns ErrObjectOverfill.
// Batch size and max batches are configurable via job env BATCH_SIZE and MAX_BATCHES.
// Kind filter is configurable via job env KINDS (comma-separated list of kinds to process).
func (h *RetentionToleranceHandler) emitProgress(msg string) {
	if h.onProgress != nil {
		h.onProgress(msg)
	}
}

// asStorageContext unwraps a ChainableContext into *pkgctx.StorageContext when present.
func asStorageContext(sc pkgctx.ChainableContext) *pkgctx.StorageContext {
	if s, ok := sc.(*pkgctx.StorageContext); ok {
		return s
	}
	return nil
}

// Execute runs retention tolerance via the pipeline (INGEST → NORMALIZE → FINALIZE).
func (h *RetentionToleranceHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return RunRetentionToleranceViaPipeline(ctx, h, job)
}

func (h *RetentionToleranceHandler) loadEffectiveRetentionTolerances(
	ctx context.Context,
	jobID string,
	kindFilter map[string]bool,
) (map[string]config.ParsedKindTolerance, []string, error) {
	h.emitProgress("Loading retention tolerance config...")
	loader := config.NewRetentionToleranceLoader(h.projectRoot)
	cfg, err := loader.Load()
	if err != nil {
		RetentionToleranceLog(h.logger).Error(LogEventRetentionToleranceConfigLoadFailed, err).
			JobID(jobID).
			String("config_path", loader.GetConfigPath()).
			Log()
		return nil, nil, errfmt.Newf("load retention tolerance config").Wrap(err)
	}

	h.emitProgress("Merging config with bucketing strategies...")
	effective := h.mergeStrategyTolerance(ctx, cfg, jobID)
	if len(effective) == 0 {
		h.emitProgress("No kinds configured for retention tolerance, skipping.")
		RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceNoKindsConfiguredSkip).
			JobID(jobID).
			Log()
		return nil, nil, nil
	}

	if kindFilter != nil {
		filtered := make(map[string]config.ParsedKindTolerance)
		for kind, tol := range effective {
			if kindFilter[kind] {
				filtered[kind] = tol
			}
		}
		effective = filtered
		if len(effective) == 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceNoKindsAfterFilterSkip).
				JobID(jobID).
				Log()
			return nil, nil, nil
		}
	}

	var kindsWithWork []string
	for kind, tol := range effective {
		if tol.ArchiveEnabled || tol.CleanupEnabled || tol.MaxCount > 0 {
			kindsWithWork = append(kindsWithWork, kind)
		}
	}
	sort.Slice(kindsWithWork, func(i, j int) bool {
		pi, pj := retentionKindPriority(kindsWithWork[i]), retentionKindPriority(kindsWithWork[j])
		if pi != pj {
			return pi < pj
		}
		return kindsWithWork[i] < kindsWithWork[j]
	})
	return effective, kindsWithWork, nil
}

func (h *RetentionToleranceHandler) processKindRetention(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	tol config.ParsedKindTolerance,
	batchSize, maxBatches, bulkDeleteWorkers int,
) (kindArchived, kindDeleted int, err error) {
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, asStorageContext(storageCtx))
		if !ok || len(coverage) == 0 {
			h.emitProgress("Skipping audit_event retention: no audit_aggregation_metric aggregates exist yet.")
			return 0, 0, nil
		}
	}

	if tol.ArchiveEnabled && kind != objects.KindAuditEvent {
		if skipArchiveForOldestIDsPath(kind, tol.ProtectStatuses) {
			h.emitProgress(fmt.Sprintf("Skipping archive for %s (empty protect_statuses → OldestIDs cleanup/enforce)", kind))
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceSkippedArchiveOldestIDsPath).
				JobID(jobID).
				Kind(kind).
				Log()
		} else {
			archiveCutoff := time.Now().UTC().Add(-tol.ArchiveAfter)
			archived := h.archiveOldObjects(ctx, secCtx, storageCtx, jobID, kind, archiveCutoff, batchSize, maxBatches)
			kindArchived = archived
			if archived > 0 {
				RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceArchivedByTolerance).
					JobID(jobID).
					Kind(kind).
					Int("count", archived).
					Log()
			}
		}
	}

	if tol.CleanupEnabled {
		cleanupCutoff := time.Now().UTC().Add(-tol.CleanupAfter)
		deleted := h.cleanupOldObjects(ctx, secCtx, asStorageContext(storageCtx), jobID, kind, cleanupCutoff, tol.ProtectStatuses, batchSize, maxBatches, bulkDeleteWorkers)
		kindDeleted += deleted
		if deleted > 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceCleanedUpByTolerance).
				JobID(jobID).
				Kind(kind).
				Int("count", deleted).
				Log()
		}
	}

	if tol.MaxCount > 0 {
		deleted, overfillErr := h.enforceMaxCount(ctx, secCtx, storageCtx, jobID, kind, tol.MaxCount, tol.ProtectStatuses, batchSize, maxBatches, bulkDeleteWorkers)
		if overfillErr != nil {
			return kindArchived, kindDeleted, overfillErr
		}
		kindDeleted += deleted
		if deleted > 0 {
			RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceKindEnforcedMaxCountDeleted).
				JobID(jobID).
				Kind(kind).
				Deleted(deleted).
				MaxCount(tol.MaxCount).
				Log()
		}
	}

	if h.projectRoot != emptyValue {
		if flushErr := caspkg.GetListingIndexWriteQueueForProjectRoot(h.projectRoot).FlushKind(kind, 5*time.Second); flushErr != nil {
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceCASIndexFlushNonFatal).
				WithFields(append(jobLogFieldsByIDAndErr(jobID, flushErr), logging.String("kind", kind))...).
				Log()
		}
	}

	if kindArchived > 0 || kindDeleted > 0 {
		WriteJobProgress(h.projectRoot, jobID, map[string]any{
			objects.FieldKeyEventType: "progress",
			KeyJobID:                  jobID,
			objects.FieldKeyJobType:   JobTypeRetentionTolerance,
			objects.FieldKeyKind:      kind,
			ProgressKeyArchived:       kindArchived,
			ProgressKeyDeleted:        kindDeleted,
		})
	}
	return kindArchived, kindDeleted, nil
}

func (h *RetentionToleranceHandler) emitRetentionInfluxSummary(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	kindsWithWork []string,
	kindDeletedMap, kindArchivedMap map[string]int,
) {
	h.emitProgress("\n--- Retention Influx vs Cleanup Summary (Last 24h) ---")
	yesterday := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	for _, kind := range kindsWithWork {
		deleted := kindDeletedMap[kind]
		archived := kindArchivedMap[kind]
		createdCount, countErr := h.storage.Count(ctx, secCtx, storagepkg.ListFilter{
			Kind: kind,
			Filters: map[string]any{
				objects.FieldKeyCreatedAt: map[string]any{
					"$gte": yesterday,
				},
			},
		})
		logging.LogSwallowedError(countErr)
		netInflux := createdCount - deleted
		trend := when.Result[string]().
			When(func() bool { return netInflux > 0 }).
			Then(func() string {
				return fmt.Sprintf("📈 LOSING GROUND (influx > cleanup): +%d net objects in system", netInflux)
			}).
			OrElseWhen(func() bool { return netInflux < 0 }).
			Then(func() string {
				return fmt.Sprintf("📉 GAINING GROUND (cleanup > influx): %d net objects in system", netInflux)
			}).
			OrElse(func() string {
				return "⚖️ STABLE (influx matches cleanup exactly)"
			}).
			Run()
		summaryMsg := fmt.Sprintf(" - %s: Created=%d, Deleted=%d, Archived=%d | Trend: %s", kind, createdCount, deleted, archived, trend)
		h.emitProgress(summaryMsg)
		RetentionToleranceLog(h.logger).Info(summaryMsg).Log()
	}
	h.emitProgress("------------------------------------------------------\n")
}

// executeRetentionToleranceCore runs the retention logic. Called from RunRetentionToleranceViaPipeline NORMALIZE stage. Caller must set storagepkg.WithCLIOperation on ctx.
func (h *RetentionToleranceHandler) executeRetentionToleranceCore(ctx context.Context, job *ScheduledJob) error {
	// Progress is committed per batch (archive/cleanup/enforce); timeout does not lose work. BATCH_SIZE/MAX_BATCHES/BULK_DELETE_WORKERS and job max_runtime_seconds control capacity (default 750*120 allows 90k deletes per kind per phase).
	h.emitProgress("Starting retention tolerance (archive and cleanup)...")
	RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceStarted).
		JobID(job.ID).
		Log()

	batchSize, maxBatches := getBatchConfig(job)
	bulkDeleteWorkers := getBulkDeleteWorkers(job)
	kindFilter := getKindFilter(job)

	effective, kindsWithWork, err := h.loadEffectiveRetentionTolerances(ctx, job.ID, kindFilter)
	if err != nil || len(effective) == 0 {
		return err
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	var totalArchived, totalDeleted int
	var casEntityStewardshipWork bool
	kindArchivedMap := make(map[string]int)
	kindDeletedMap := make(map[string]int)
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i, kind := range kindsWithWork {
		if err := interrupt.Check(ctx); err != nil {
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceCancelled).
				JobID(job.ID).
				Int("kinds_processed", i).
				WithError(err).
				Log()
			return err
		}
		tol := effective[kind]
		h.emitProgress(fmt.Sprintf("Processing kind %d/%d: %s...", i+1, len(kindsWithWork), kind))

		kindArchived, kindDeleted, procErr := h.processKindRetention(ctx, secCtx, storageCtx, job.ID, kind, tol, batchSize, maxBatches, bulkDeleteWorkers)
		if procErr != nil {
			return procErr
		}
		totalArchived += kindArchived
		totalDeleted += kindDeleted
		kindArchivedMap[kind] = kindArchived
		kindDeletedMap[kind] = kindDeleted
		if (kindArchived > 0 || kindDeleted > 0) && !storagepkg.StreamStorageEnabledForKind(kind) {
			casEntityStewardshipWork = true
		}

		// Explicitly run GC between kinds to prevent memory accumulation in catch-all daily sweeps.
		runtime.GC()
	}

	h.emitRetentionInfluxSummary(ctx, secCtx, kindsWithWork, kindDeletedMap, kindArchivedMap)

	h.emitProgress("Retention tolerance completed.")
	WriteJobOutcome(h.projectRoot, job.ID, JobTypeRetentionTolerance, map[string]any{
		OutcomeKeyKindsProcessed: len(kindsWithWork),
		OutcomeKeyTotalArchived:  totalArchived,
		OutcomeKeyTotalDeleted:   totalDeleted,
	})
	if h.projectRoot != emptyValue && casEntityStewardshipWork {
		detail := fmt.Sprintf("job_id=%s|archived=%d|deleted=%d", job.ID, totalArchived, totalDeleted)
		if err := datacell.EnqueueStewardMaintenance(ctx, h.projectRoot, datacell.ProfileCASEntity,
			datacell.MaintenanceOp{Name: datacell.MaintenanceOpRetentionSweep, Detail: detail}, h.logger); err != nil {
			SLog(h.logger).Warn("Failed to enqueue steward maintenance after retention sweep").WithError(err).Log()
		}
	}

	if h.projectRoot != emptyValue {
		// Enforce STREAM_KIND_STEWARDSHIP.md contract: stream registries are compacted, and orphaned segments
		// are GC'd, and runtime delta overlays are processed after a successful retention tolerance cycle.
		// When KINDS is set, only steward those kinds (dedicated jobs must not walk every HV stream).
		// TRACK: follow-up in kernel backlog
		storagepkg.PostRetentionStreamStewardshipFiltered(h.projectRoot, job.ID, h.logger, kindFilter)
	}

	return nil
}

func (h *RetentionToleranceHandler) applyBucketingStrategyTolerances(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	effective map[string]config.ParsedKindTolerance,
	jobID string,
) {
	storageCtx := pkgctx.GetStorageContext()
	filter := storagepkg.ListFilter{Kind: objects.KindBucketingStrategy}
	result, err := h.storage.List(ctx, secCtx, storageCtx, filter)
	if err != nil || len(result.Objects) == 0 {
		return
	}
	for _, obj := range result.Objects {
		enabled, _ := obj[objects.FieldKeyEnabled].(bool)
		if !enabled {
			continue
		}
		rtAny, ok := obj[objects.FieldKeyRetentionTolerance]
		if !ok {
			continue
		}
		rtAny, ok = nildecode.DecodeNonNilPayload[any](rtAny)
		if !ok {
			continue
		}
		rt, ok := rtAny.(map[string]any)
		if !ok {
			continue
		}
		appliesTo, _ := obj[objects.FieldKeyAppliesTo].([]any)
		if len(appliesTo) == 0 {
			continue
		}
		for _, k := range appliesTo {
			kind, _ := k.(string)
			if kind == emptyValue {
				continue
			}
			tol, parseErr := config.ParseToleranceFromMap(rt, kind)
			if parseErr != nil {
				RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceSkipStrategyForKind).
					WithFields(append(jobLogFieldsByIDAndErr(jobID, parseErr), logging.String("kind", kind))...).
					Log()
				continue
			}
			effective[kind] = tol
		}
	}
}

func (h *RetentionToleranceHandler) loadConfiguredTolerances(cfg *config.RetentionToleranceConfig, jobID string) map[string]config.ParsedKindTolerance {
	effective := make(map[string]config.ParsedKindTolerance)
	for _, kind := range cfg.EnabledKinds() {
		tol, err := cfg.GetToleranceForKind(kind)
		if err != nil {
			RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceSkipKindConfigError).
				WithFields(append(jobLogFieldsByIDAndErr(jobID, err), logging.String("kind", kind))...).
				Log()
			continue
		}
		effective[kind] = tol
	}
	return effective
}

func (h *RetentionToleranceHandler) applyDefaultToleranceForKind(
	cfg *config.RetentionToleranceConfig,
	effective map[string]config.ParsedKindTolerance,
	kind string,
	count int,
) {
	tol, cfgErr := cfg.GetToleranceForKind(kind)
	if cfgErr != nil {
		return
	}
	effective[kind] = tol
	msg := fmt.Sprintf(strutil.GlyphWarning+" Safe default retention tolerance automatically applied to unconfigured kind %q (%d objects found). Configure this kind explicitly in retention_tolerance.yaml to override.", kind, count)
	h.emitProgress(msg)
	RetentionToleranceLog(h.logger).Warn(msg).Log()
}

// mergeStrategyTolerance builds kind -> ParsedKindTolerance from YAML, overrides with bucketing_strategy.retention_tolerance for applies_to kinds,
// and auto-enrolls non-catalog, non-kernel-critical unconfigured kinds that have existing objects.
func (h *RetentionToleranceHandler) mergeStrategyTolerance(ctx context.Context, cfg *config.RetentionToleranceConfig, jobID string) map[string]config.ParsedKindTolerance {
	effective := h.loadConfiguredTolerances(cfg, jobID)
	if h.storage == nil {
		return effective
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	h.applyBucketingStrategyTolerances(ctx, secCtx, effective, jobID)

	mapper := objects.GetGlobalKindMapper()
	if mapper == nil {
		return effective
	}
	for _, kind := range mapper.GetAllKinds() {
		if _, ok := effective[kind]; ok || isCatalogKind(kind) {
			continue
		}
		// Never auto-enroll a kernel-critical kind: archived is not in DefaultProtectStatuses,
		// so auto-enrollment would make archived process-history objects collectable.
		if objects.IsKernelCriticalKind(kind) {
			RetentionToleranceLog(h.logger).Debug("retention: skipping kernel-critical kind for auto-enrollment").
				WithFields(logging.String("kind", kind)).
				Log()
			continue
		}
		count, err := h.storage.Count(ctx, secCtx, storagepkg.ListFilter{Kind: kind})
		if err == nil && count > 0 {
			h.applyDefaultToleranceForKind(cfg, effective, kind, count)
		}
	}
	return effective
}

func isCatalogKind(kind string) bool {
	switch kind {
	case "roadmap", "goal", "requirement", "milestone", "policy", "rule", "template", "persona", "role",
		"object_spec", "doc_entry", "capability", "important_date", "vocabulary_scheme", "glossary_term",
		"glossary_term_relation", "brand", "organization", "division", "department", "team",
		"team_configuration", "keystore_entry", "auth_strategy", "account",
		"prompt_template", "agent_skill", "watchdog_registration", "lifecycle", "resolver", "namespace",
		"namespace_registry", "provider_profile", "scenario", "strategic_context",
		"field_registry", "extensible_object", "command_spec", "partnership", "corporate_initiative",
		"organizational_change",
		"stakeholder_profile", "library", "workflow", "vitality_report", "maturation_report",
		"risk_blocker", "capacity_advertisement", "compute_advertisement", "fission_event",
		"partner_profile", "provider_profile_relation",
		"stakeholder_profile_relation",
		// Process Q&A: no lifecycle archive status; safe-default retention was writing invalid status=archived.
		"question":
		return true
	default:
		return false
	}
}

func (h *RetentionToleranceHandler) listAndArchiveBatch(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind, archiveStatus string,
	filters map[string]any,
	batchSize int,
) (int, int, bool) {
	result, err := h.storage.List(ctx, secCtx, asStorageContext(storageCtx), storagepkg.ListFilter{
		Kind:    kind,
		Filters: filters,
		Limit:   batchSize,
	})
	if err != nil || len(result.Objects) == 0 {
		return 0, 0, false
	}
	return h.archiveListedObjects(ctx, secCtx, jobID, kind, archiveStatus, result.Objects), len(result.Objects), true
}

func (h *RetentionToleranceHandler) archiveObjectsByIDChunks(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind, cutoffStr, archiveStatus string,
	allIDs []string,
	batchSize, maxBatches int,
) int {
	totalArchived := 0
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for i := 0; i < len(allIDs); i += batchSize {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		if maxBatches != retentionToleranceUnlimitedMaxBatches && (i/batchSize) >= maxBatches {
			break
		}
		end := i + batchSize
		if end > len(allIDs) {
			end = len(allIDs)
		}
		h.emitProgress(fmt.Sprintf("Archive %s: batch %d/%d (using ID pagination)...", kind, (i/batchSize)+1, (len(allIDs)+batchSize-1)/batchSize))
		chunkFilters := map[string]any{
			objects.FieldKeyID:        map[string]any{"$in": allIDs[i:end]},
			objects.FieldKeyCreatedAt: map[string]any{"$lt": cutoffStr},
			objects.FieldKeyStatus:    map[string]any{"$ne": archiveStatus},
		}
		if kind == objects.KindPriorityPlan {
			chunkFilters[objects.FieldKeyStatus] = objects.ObjectStatusComplete
		}
		archived, _, ok := h.listAndArchiveBatch(ctx, secCtx, storageCtx, jobID, kind, archiveStatus, chunkFilters, batchSize)
		if ok {
			totalArchived += archived
		}
	}
	return totalArchived
}

func (h *RetentionToleranceHandler) archiveObjectsByPagedList(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind, archiveStatus string,
	filters map[string]any,
	batchSize, maxBatches int,
) int {
	totalArchived := 0
	interrupt := concurrency.NewInterruptChecker(concurrency.DefaultInterruptCheckFrequency)
	for batch := 0; batch < maxBatches; batch++ {
		if err := interrupt.Check(ctx); err != nil {
			break
		}
		if maxBatches == retentionToleranceUnlimitedMaxBatches {
			h.emitProgress(fmt.Sprintf("Archive %s: batch %d (unlimited cap)...", kind, batch+1))
		} else {
			h.emitProgress(fmt.Sprintf("Archive %s: batch %d/%d...", kind, batch+1, maxBatches))
		}
		n, listed, ok := h.listAndArchiveBatch(ctx, secCtx, storageCtx, jobID, kind, archiveStatus, filters, batchSize)
		if !ok || n == 0 {
			break
		}
		totalArchived += n
		if h.projectRoot != emptyValue {
			if queue := caspkg.GetListingIndexWriteQueueForProjectRoot(h.projectRoot); queue != nil {
				logging.LogSwallowedError(queue.FlushKind(kind, 5*time.Second))
			}
		}
		if n < listed {
			break
		}
	}
	return totalArchived
}

// archiveOldObjects lists objects of kind with created_at < cutoff and status != archiveStatus,
// then bulk-updates to the kind's lifecycle archive status. Skips kinds with no archive:true
// status (must not invent literal "archived" — that churned questions into Layer-1 error).
// TRACK: follow-up in kernel backlog
func (h *RetentionToleranceHandler) archiveOldObjects(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx pkgctx.ChainableContext,
	jobID, kind string,
	cutoff time.Time,
	batchSize, maxBatches int,
) int {
	if ctx.Err() != nil {
		return 0
	}
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, asStorageContext(storageCtx))
		if !ok || len(coverage) == 0 {
			return 0
		}
	}
	archiveStatus, ok := objects.ArchiveStatusForKind(kind)
	if !ok {
		RetentionToleranceLog(h.logger).Info(LogEventRetentionToleranceArchiveSkippedNoLifecycleStatus).
			JobID(jobID).
			Kind(kind).
			Log()
		return 0
	}
	batchSize, maxBatches = normalizeRetentionBatchLimits(batchSize, maxBatches)

	cutoffStr := cutoff.Format(time.RFC3339)
	filters := map[string]any{
		objects.FieldKeyCreatedAt: map[string]any{"$lt": cutoffStr},
		objects.FieldKeyStatus:    map[string]any{"$ne": archiveStatus},
	}
	if kind == objects.KindPriorityPlan {
		// Only last-child-complete plans are promote→archived candidates.
		filters[objects.FieldKeyStatus] = objects.ObjectStatusComplete
	}

	if allIDs := h.collectCASOldestRetentionIDs(kind, batchSize, maxBatches); len(allIDs) > 0 {
		return h.archiveObjectsByIDChunks(ctx, secCtx, storageCtx, jobID, kind, cutoffStr, archiveStatus, allIDs, batchSize, maxBatches)
	}
	return h.archiveObjectsByPagedList(ctx, secCtx, storageCtx, jobID, kind, archiveStatus, filters, batchSize, maxBatches)
}

// archiveListedObjects archives a List page: complete priority_plans via promote
// membrane; other kinds via BulkUpdate (plan-linked BLIs under non-archived plans skipped).
func (h *RetentionToleranceHandler) archiveListedObjects(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	jobID, kind, archiveStatus string,
	objs []map[string]any,
) int {
	if len(objs) == 0 {
		return 0
	}
	if kind == objects.KindAuditEvent {
		coverage, ok := loadAuditAggregationCoverage(ctx, h.storage, secCtx, nil)
		if !ok || len(coverage) == 0 {
			return 0
		}
		objs = coverage.filterObjects(objs)
		if len(objs) == 0 {
			return 0
		}
	}
	var toUpdate []storagepkg.BulkUpdateItem
	archived := 0
	for _, obj := range objs {
		id, _ := obj[objects.FieldKeyID].(string)
		if id == emptyValue {
			continue
		}
		if kind == objects.KindSchedulerJob {
			execMode, _ := obj[objects.FieldKeyExecutionMode].(string)
			if execMode == "reusable" {
				continue
			}
		}
		if !retentionArchiveCandidate(ctx, secCtx, h.storage, kind, obj, archiveStatus) {
			continue
		}
		if kind == objects.KindPriorityPlan {
			if err := h.archiveViaPromoteMembrane(ctx, secCtx, jobID, id); err != nil {
				RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceBulkUpdateArchiveFailed).
					WithFields(append(jobLogFieldsByIDAndErr(jobID, err),
						logging.String("kind", kind),
						logging.String("seed_id", id),
						logging.String("path", "promote_membrane"))...).
					Log()
				continue
			}
			archived++
			continue
		}
		toUpdate = append(toUpdate, storagepkg.BulkUpdateItem{
			ID:      id,
			Updates: map[string]any{objects.FieldKeyStatus: archiveStatus},
		})
	}
	if len(toUpdate) == 0 {
		return archived
	}
	bulkResult, err := h.storage.BulkUpdate(ctx, secCtx, toUpdate)
	if err != nil {
		RetentionToleranceLog(h.logger).Warn(LogEventRetentionToleranceBulkUpdateArchiveFailed).
			WithFields(append(jobLogFieldsByIDAndErr(jobID, err), logging.String("kind", kind))...).
			Log()
		return archived
	}
	storagepkg.InvalidateListCacheForKind(kind)
	return archived + bulkResult.SuccessCount
}

func normalizeRetentionBatchLimits(batchSize, maxBatches int) (int, int) {
	if batchSize <= 0 {
		batchSize = defaultRetentionToleranceBatchSize
	}
	switch {
	case maxBatches == -1:
		maxBatches = retentionToleranceUnlimitedMaxBatches
	case maxBatches <= 0:
		maxBatches = defaultRetentionToleranceMaxBatches
	}
	return batchSize, maxBatches
}

func buildStatusExclusionFilter(protectStatuses []string) map[string]any {
	filters := map[string]any{}
	if len(protectStatuses) > 0 {
		filters[objects.FieldKeyStatus] = map[string]any{"$nin": protectStatuses}
	}
	return filters
}
