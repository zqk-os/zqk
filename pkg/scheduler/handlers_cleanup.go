package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	baseMetricEnum "github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/metrics"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/when"
)

// Log events for autofix_batch_cleanup handler (POL-CODE-007 stable keys).
const (
	LogEventAutofixBatchCleanupJobStart                  = JobTypeAutofixBatchCleanup + "_job_start"
	LogEventAutofixBatchCleanupSkipNoAutofixDir          = JobTypeAutofixBatchCleanup + "_skip_no_autofix_dir"
	LogEventAutofixBatchCleanupReadAutofixDirFailed      = JobTypeAutofixBatchCleanup + "_read_autofix_dir_failed"
	LogEventAutofixBatchCleanupRemovedOldUnprocessedFile = JobTypeAutofixBatchCleanup + "_removed_old_unprocessed_file"
	LogEventAutofixBatchCleanupReadBatchFileFailed       = JobTypeAutofixBatchCleanup + "_read_batch_file_failed"
	LogEventAutofixBatchCleanupParseBatchFileFailed      = JobTypeAutofixBatchCleanup + "_parse_batch_file_failed"
	LogEventAutofixBatchCleanupBatchFileMissingBatchID   = JobTypeAutofixBatchCleanup + "_batch_file_missing_batch_id"
	LogEventAutofixBatchCleanupMetricBuildFailed         = JobTypeAutofixBatchCleanup + "_metric_build_failed"
	LogEventAutofixBatchCleanupMetricCreateFailed        = JobTypeAutofixBatchCleanup + "_metric_create_failed"
	LogEventAutofixBatchCleanupPersistErrorRecordFailed  = JobTypeAutofixBatchCleanup + "_persist_error_record_failed"
	LogEventAutofixBatchCleanupMetricErrorPersisted      = JobTypeAutofixBatchCleanup + "_metric_error_persisted"
	LogEventAutofixBatchCleanupDeleteBatchFileFailed     = JobTypeAutofixBatchCleanup + "_delete_batch_file_failed"
	LogEventAutofixBatchCleanupJobCompleted              = JobTypeAutofixBatchCleanup + "_job_completed"
	LogEventAutofixBatchCleanupPartialErrors             = JobTypeAutofixBatchCleanup + "_partial_errors"
)

// AutofixBatchCleanupHandler cleans up processed auto-fix batch files
type AutofixBatchCleanupHandler struct {
	storage     storagepkg.ObjectStorageProvider
	logger      logging.Logger
	slog        *SchedulerLogRoot
	projectRoot string
}

// NewAutofixBatchCleanupHandler creates a new autofix batch cleanup handler
// NewAutofixBatchCleanupHandler creates a new autofix batch cleanup handler
func NewAutofixBatchCleanupHandler(storage storagepkg.ObjectStorageProvider, projectRoot string) AutofixBatchCleanupHandlerInterface {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	return &AutofixBatchCleanupHandler{
		storage:     storage,
		logger:      logger,
		slog:        SLog(logger),
		projectRoot: projectRoot,
	}
}

func (h *AutofixBatchCleanupHandler) schedulerLog() *SchedulerLogRoot {
	if h.slog != nil {
		return h.slog
	}
	return SLog(h.logger)
}

// Default max age for unprocessed AUTOFIX-*.json batch files (hours). Older files are deleted to avoid piling up.
// Use 1 so that an hourly job run removes unprocessed files from the previous hour(s). Set job env AUTOFIX_BATCH_MAX_AGE_HOURS=0 to delete all unprocessed.
const defaultAutofixBatchMaxAgeHours = 1

// maxErrorTitleLength caps the title length for error records so we stay within field limits.
const maxErrorTitleLength = 200

// buildBatchMetricErrorRecord builds a minimal base_metric with status=error for a failed create.
// Callers can persist it so the failure is queryable (e.g. filter status=error); remediation: run `zqk system check --verbose`.
func buildBatchMetricErrorRecord(metricID, batchID, nowStr string, createErr error) map[string]any {
	errMsg := "unknown error"
	if createErr != nil {
		errMsg = createErr.Error()
	}
	title := fmt.Sprintf("Auto-fix batch %s: create failed - %s", batchID, errMsg)
	if runes := []rune(title); len(runes) > maxErrorTitleLength {
		title = string(runes[:maxErrorTitleLength-3]) + "..."
	}
	builder := instance_builders.NewForKind(objects.KindBaseMetric, objects.DefaultSchemaVersion)
	builder.SetID(metricID)
	builder.SetStatus(string(baseMetricEnum.StatusError))
	builder.SetField(objects.FieldKeyTitle, title)
	builder.SetField(objects.FieldKeyMetricType, "system").
		SetField(objects.FieldKeySource, "auto_fix_batch").
		SetField(objects.FieldKeyTags, []string{"system", "auto_fix", "batch_processing", "error"}).
		SetField(objects.FieldKeyCollectionCount, 0).
		SetField(objects.FieldKeyFirstSeen, nowStr).
		SetField(objects.FieldKeyLastSeen, nowStr)
	builder.SetField(objects.FieldKeyBatchID, batchID)
	obj, err := builder.Build()
	if err != nil {
		return nil
	}
	return obj
}

// Execute runs autofix batch cleanup via the pipeline (INGEST → NORMALIZE → FINALIZE).
func (h *AutofixBatchCleanupHandler) Execute(ctx context.Context, job *ScheduledJob) error {
	return RunAutofixBatchCleanupViaPipeline(ctx, h, job)
}

func autofixBatchCutoff(job *ScheduledJob) time.Time {
	maxAgeHours := defaultAutofixBatchMaxAgeHours
	if job != nil && job.EnvironmentVariables != nil {
		if s, ok := job.EnvironmentVariables[EnvKeyAutofixBatchMaxAgeHours]; ok && s != emptyValue {
			if n, err := strconv.Atoi(s); err == nil && n >= 0 {
				maxAgeHours = n
			}
		}
	}
	return time.Now().Add(-time.Duration(maxAgeHours) * time.Hour)
}

func (h *AutofixBatchCleanupHandler) removeOldUnprocessedAutofixFile(job *ScheduledJob, fileName, filePath string, cutoff time.Time, filesDeleted *int, errs *[]string) {
	info, err := fileutil.Stat(filePath)
	if err != nil || !info.ModTime().Before(cutoff) {
		return
	}
	if removeErr := fileutil.Remove(filePath); removeErr != nil {
		*errs = append(*errs, fmt.Sprintf("failed to delete old batch %s: %v", fileName, removeErr))
		return
	}
	*filesDeleted++
	h.schedulerLog().Debug(LogEventAutofixBatchCleanupRemovedOldUnprocessedFile).
		JobID(job.ID).
		File(fileName).
		Log()
}

func (h *AutofixBatchCleanupHandler) isAutofixBatchMetricsCaptured(ctx context.Context, secCtx *pkgctx.SecurityContext, batchID string) bool {
	if h.storage == nil || batchID == emptyValue {
		return false
	}
	storageCtx := pkgctx.GetStorageContext()
	filter := storagepkg.ListFilter{
		Kind: objects.KindBaseMetric,
		Filters: map[string]any{
			objects.FieldKeyBatchID: batchID,
		},
		Limit: 1,
	}
	result, err := h.storage.List(ctx, secCtx, storageCtx, filter)
	return err == nil && len(result.Objects) > 0
}

func buildAutofixBatchMetricObj(batchID string, batchDataMap map[string]any) (string, string, map[string]any, error) {
	progressMap, _ := batchDataMap["progress"].(map[string]any)
	processed, _ := progressMap[objects.FieldKeyProcessed].(float64)
	fixed, _ := progressMap[objects.FieldKeyFixed].(float64)
	failed, _ := progressMap[objects.FieldKeyFailed].(float64)
	skipped, _ := progressMap[objects.FieldKeySkipped].(float64)

	var duration time.Duration
	createdAtStr, _ := batchDataMap[objects.FieldKeyCreatedAt].(string)
	lastUpdateStr, _ := progressMap["last_update"].(string)
	if createdAtStr != emptyValue && lastUpdateStr != emptyValue {
		if createdAt, err := time.Parse(time.RFC3339, createdAtStr); err == nil {
			if lastUpdate, err := time.Parse(time.RFC3339, lastUpdateStr); err == nil {
				duration = lastUpdate.Sub(createdAt)
			}
		}
	}

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)
	tags := []string{"system", "auto_fix", "batch_processing"}
	if failed > 0 {
		tags = append(tags, "has_errors")
	}
	metricID := fmt.Sprintf("BAS-%d", now.UnixNano())

	builder := instance_builders.NewForKind(objects.KindBaseMetric, objects.DefaultSchemaVersion)
	builder.SetID(metricID)
	builder.SetStatus(string(baseMetricEnum.StatusImplemented))
	builder.SetField(objects.FieldKeyTitle, fmt.Sprintf("Auto-fix batch %s: %.0f processed, %.0f fixed", batchID, processed, fixed))
	builder.SetField(objects.FieldKeyMetricType, "system").
		SetField(objects.FieldKeySource, "auto_fix_batch").
		SetField(objects.FieldKeyTags, tags).
		SetField(objects.FieldKeyCollectionCount, 1).
		SetField(objects.FieldKeyFirstSeen, nowStr).
		SetField(objects.FieldKeyLastSeen, nowStr)
	builder.SetField(objects.FieldKeyBatchID, batchID)
	builder.SetField(objects.FieldKeyProcessed, int(processed))
	builder.SetField(objects.FieldKeyFixed, int(fixed))
	builder.SetField(objects.FieldKeyFailed, int(failed))
	builder.SetField(objects.FieldKeySkipped, int(skipped))
	builder.SetField(objects.FieldKeyDurationSeconds, duration.Seconds())
	if processed > 0 {
		builder.SetField(objects.FieldKeySuccessRate, float64(fixed)/float64(processed)*100.0)
	}
	metricObj, err := builder.Build()
	return metricID, nowStr, metricObj, err
}

func (h *AutofixBatchCleanupHandler) persistAutofixBatchMetric(ctx context.Context, secCtx *pkgctx.SecurityContext, batchID string, batchDataMap map[string]any, metricsCaptured *int, errs *[]string) {
	metricID, nowStr, metricObj, buildErr := buildAutofixBatchMetricObj(batchID, batchDataMap)
	if buildErr != nil {
		h.schedulerLog().Debug(LogEventAutofixBatchCleanupMetricBuildFailed).
			BatchID(batchID).
			WithError(buildErr).
			Log()
		*errs = append(*errs, fmt.Sprintf("failed to build metric for %s: %v", batchID, buildErr))
		return
	}
	metricCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	createErr := h.storage.Create(metricCtx, secCtx, metricObj)
	cancel()
	if createErr == nil {
		*metricsCaptured++
		return
	}
	h.schedulerLog().Warn(LogEventAutofixBatchCleanupMetricCreateFailed).
		BatchID(batchID).
		WithFields(logErrField(createErr)...).
		Log()
	if errObj := buildBatchMetricErrorRecord(metricID, batchID, nowStr, createErr); errObj != nil {
		if errFallback := h.storage.Create(context.Background(), secCtx, errObj); errFallback != nil { // Background: request-or-shutdown derived
			h.schedulerLog().Debug(LogEventAutofixBatchCleanupPersistErrorRecordFailed).
				BatchID(batchID).
				WithFields(logErrField(errFallback)...).
				Log()
		} else {
			*metricsCaptured++
			h.schedulerLog().Info(LogEventAutofixBatchCleanupMetricErrorPersisted).
				BatchID(batchID).
				MetricID(metricID).
				Log()
		}
	}
	*errs = append(*errs, fmt.Sprintf("batch %s: %v", batchID, createErr))
}

func (h *AutofixBatchCleanupHandler) processAutofixBatchFile(ctx context.Context, secCtx *pkgctx.SecurityContext, job *ScheduledJob, fileName, filePath string, processedFiles *[]string, metricsCaptured, filesDeleted *int, errs *[]string) {
	*processedFiles = append(*processedFiles, filePath)
	batchData, err := fileutil.ReadFile(filePath)
	if err != nil {
		h.schedulerLog().Warn(LogEventAutofixBatchCleanupReadBatchFileFailed).
			WithFields(append(jobLogFieldsWithErr(job, err), logging.String("file", fileName))...).
			Log()
		*errs = append(*errs, fmt.Sprintf("failed to read %s: %v", fileName, err))
		return
	}
	var batchDataMap map[string]any
	if err := json.Unmarshal(batchData, &batchDataMap); err != nil {
		h.schedulerLog().Warn(LogEventAutofixBatchCleanupParseBatchFileFailed).
			WithFields(append(jobLogFieldsWithErr(job, err), logging.String("file", fileName))...).
			Log()
		*errs = append(*errs, fmt.Sprintf("failed to parse %s: %v", fileName, err))
		if err := fileutil.Remove(filePath); err == nil {
			*filesDeleted++
		}
		return
	}
	batchID, _ := batchDataMap[objects.FieldKeyBatchID].(string)
	if batchID == emptyValue {
		h.schedulerLog().Warn(LogEventAutofixBatchCleanupBatchFileMissingBatchID).
			JobID(job.ID).
			File(fileName).
			Log()
		if err := fileutil.Remove(filePath); err == nil {
			*filesDeleted++
		}
		return
	}
	if h.storage != nil && !h.isAutofixBatchMetricsCaptured(ctx, secCtx, batchID) {
		h.persistAutofixBatchMetric(ctx, secCtx, batchID, batchDataMap, metricsCaptured, errs)
	}
	removeErr := fileutil.Remove(filePath)
	when.When(func() bool { return removeErr != nil }).Then(func() {
		h.schedulerLog().Warn(LogEventAutofixBatchCleanupDeleteBatchFileFailed).
			WithFields(append(jobLogFieldsWithErr(job, removeErr), logging.String("file", fileName))...).
			Log()
		*errs = append(*errs, fmt.Sprintf("failed to delete %s: %v", fileName, removeErr))
	}).OrElse(func() {
		*filesDeleted++
	}).Run()
}

// executeAutofixBatchCleanupCore cleans up processed batch files and old unprocessed AUTOFIX-*.json. Called from RunAutofixBatchCleanupViaPipeline NORMALIZE stage.
func (h *AutofixBatchCleanupHandler) executeAutofixBatchCleanupCore(ctx context.Context, job *ScheduledJob) error {
	h.schedulerLog().Info(LogEventAutofixBatchCleanupJobStart).
		JobID(job.ID).
		Log()

	autofixDir := filepath.Join(h.projectRoot, paths.ProjectDataDir, "autofix")
	if _, err := fileutil.Stat(autofixDir); fileutil.IsNotExist(err) {
		h.schedulerLog().Debug(LogEventAutofixBatchCleanupSkipNoAutofixDir).
			JobID(job.ID).
			Log()
		return nil
	}

	cutoff := autofixBatchCutoff(job)
	entries, err := fileutil.ReadDir(autofixDir)
	if err != nil {
		h.schedulerLog().Error(LogEventAutofixBatchCleanupReadAutofixDirFailed, err).
			JobID(job.ID).
			Log()
		return errfmt.Newf("failed to read autofix directory").Wrap(err)
	}

	var processedFiles []string
	var metricsCaptured int
	var filesDeleted int
	var errors []string
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fileName := entry.Name()
		filePath := filepath.Join(autofixDir, fileName)
		if strings.HasPrefix(fileName, "AUTOFIX-") && strings.HasSuffix(fileName, ".json") {
			h.removeOldUnprocessedAutofixFile(job, fileName, filePath, cutoff, &filesDeleted, &errors)
			continue
		}
		if !strings.HasPrefix(fileName, "FIXED_") && !strings.HasPrefix(fileName, "PROCESSED_") {
			continue
		}
		h.processAutofixBatchFile(ctx, secCtx, job, fileName, filePath, &processedFiles, &metricsCaptured, &filesDeleted, &errors)
	}

	h.schedulerLog().Info(LogEventAutofixBatchCleanupJobCompleted).
		JobID(job.ID).
		FilesProcessed(len(processedFiles)).
		MetricsCaptured(metricsCaptured).
		FilesDeleted(filesDeleted).
		Int("errors", len(errors)).
		Log()
	if len(errors) > 0 {
		h.schedulerLog().Warn(LogEventAutofixBatchCleanupPartialErrors).
			JobID(job.ID).
			ErrorCount(len(errors)).
			Log()
	}
	return nil
}
