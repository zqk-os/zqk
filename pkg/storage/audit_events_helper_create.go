// Extracted from audit_events_helper.go (BLI-CEF-STORAGE-DECOMPOSE-001).
package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// isFailClosedAuditEvent reports whether an audit event must be persisted fail-closed.
// Medium+/critical events and any target_id job-lifecycle events must fail or quarantine
// originating operations rather than silently swallowing persist errors.
func isFailClosedAuditEvent(options *AuditEventOptions) bool {
	if options == nil {
		return false
	}
	sev := strings.ToLower(options.Severity)
	if sev == "medium" || sev == "high" || sev == "critical" {
		return true
	}
	if options.TargetID != "" {
		if options.TargetKind == objects.KindSchedulerJob ||
			strings.HasPrefix(options.EventType, "scheduler_job_") ||
			options.EventType == audit.EventTypeSchedulerJobStarted ||
			options.EventType == audit.EventTypeSchedulerJobCompleted {
			return true
		}
	}
	return false
}

func CreateAuditEventWithBuilder(
	ctx context.Context,
	projectRoot string,
	secCtx *pkgctx.SecurityContext,
	storageProvider ObjectStorageProvider,
	options *AuditEventOptions,
) error {
	failClosed := isFailClosedAuditEvent(options)

	if projectRoot == emptyValue {
		return failAuditEventIfClosed(options, failClosed, fmt.Errorf("fail-closed audit event failed: project root is empty"))
	}
	if audit.IsCreatingEventContext(ctx) {
		return nil
	}

	audit.ApplySessionEnv(options)
	defer audit.BeginEventCreation()()
	ctx = audit.WithCreatingEvent(ctx)

	resolvedProvider, err := resolveAuditEventStorageProvider(ctx, projectRoot, storageProvider)
	if err != nil {
		return failAuditEventIfClosed(options, failClosed, err)
	}

	now := time.Now().UTC()
	auditDir := audit.MonthlyDir(projectRoot, now)
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err != nil {
		return failAuditEventIfClosed(options, failClosed, err)
	}

	ids, auditID, builder, err := prepareAuditEventBuilder(ctx, auditDir, projectRoot, secCtx, resolvedProvider, now, options)
	if err != nil {
		return failAuditEventIfClosed(options, failClosed, err)
	}

	buf, usedCAS := prepareAuditEventBuffer(projectRoot, secCtx, resolvedProvider)
	dispatched := audit.Dispatch(ctx, secCtx, builder, auditID, options, audit.DispatchDeps{
		Store:   resolvedProvider,
		Buffer:  buf,
		IDs:     ids,
		Metrics: GetGlobalAuditMetricsCollector(),
		UsedCAS: usedCAS,
		IsAlreadyExists: func(err error) bool {
			return audit.IsAlreadyExists(err, ErrObjectExists, ConstAuditAlreadyExists)
		},
	})
	if done, dispatchErr := handleAuditEventDispatchOutcome(auditID, options, failClosed, dispatched); done {
		return dispatchErr
	}

	if dispatched.BufferAddErr != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBufferAddFailedImmediate).
			String(logKeyAuditID, auditID).
			WithError(dispatched.BufferAddErr).
			Log()
	}
	if eventID := audit.CacheableEventID(dispatched); eventID != emptyValue {
		updateHighVolumeEventCacheOnCreate(ctx, resolvedProvider, eventID, dispatched.Instance, options)
	}

	return handleAuditEventPersistOutcome(auditID, options, failClosed, dispatched)
}

func failAuditEventIfClosed(options *AuditEventOptions, failClosed bool, err error) error {
	if !failClosed {
		return nil
	}
	if options != nil && options.OnError != nil {
		options.OnError(err)
	}
	return err
}

func resolveAuditEventStorageProvider(
	ctx context.Context,
	projectRoot string,
	storageProvider ObjectStorageProvider,
) (ObjectStorageProvider, error) {
	if storageProvider != nil {
		return storageProvider, nil
	}
	provider, err := cachedStorageProviders.GetOrCreate(ctx, projectRoot)
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditStorageProviderUnavailable).
			WithError(err).
			Log()
		return nil, err
	}
	return provider, nil
}

func prepareAuditEventBuilder(
	ctx context.Context,
	auditDir, projectRoot string,
	secCtx *pkgctx.SecurityContext,
	storageProvider ObjectStorageProvider,
	now time.Time,
	options *AuditEventOptions,
) (audit.IDAllocator, string, instance_builders.InstanceBuilder, error) {
	var ids audit.IDAllocator = GetAuditIDGenerator(ctx, auditDir, storageProvider)
	auditID, err := ids.GenerateNextID()
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditIDGenerateFailed).
			String(logKeyAuditDir, auditDir).
			WithError(err).
			Log()
		return nil, "", nil, err
	}

	actor := audit.ResolveActor(secCtx, options.CreatedBy)
	eventType, metadata := NormalizeAuditEventType(options.EventType, options.Metadata)
	options.EventType = eventType
	options.Metadata = metadata

	createdAt := options.CreatedAt
	if createdAt == emptyValue {
		createdAt = now.Format(time.RFC3339)
	}

	builder, err := audit.NewEventBuilder()
	if err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBuilderUnavailable).
			String(logKeyAuditID, auditID).
			WithError(err).
			Log()
		return nil, "", nil, err
	}
	audit.PopulateEvent(builder, auditID, projectRoot, actor, createdAt, options)
	return ids, auditID, builder, nil
}

func prepareAuditEventBuffer(
	projectRoot string,
	secCtx *pkgctx.SecurityContext,
	storageProvider ObjectStorageProvider,
) (audit.Buffer, bool) {
	buffer := GetGlobalBufferRegistry().GetOrCreate(projectRoot, secCtx)
	buffer.SetProjectRoot(projectRoot)
	if secCtx != nil {
		buffer.SetSecurityContext(secCtx)
	}

	usedCAS := false
	if fileStorage, ok := storageProvider.(*FileObjectStorage); ok {
		buffer.SetFileStorage(fileStorage)
		usedCAS = fileStorage.usesContentAddressableStorage(auditEventKind)
	}

	if err := InitializeGlobalBufferWithConfig(projectRoot, secCtx); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBufferInitFailedContinueDefaults).
			String(logKeyProjectRoot, projectRoot).
			WithError(err).
			Log()
	}
	return buffer, usedCAS
}

func handleAuditEventDispatchOutcome(
	auditID string,
	options *AuditEventOptions,
	failClosed bool,
	dispatched audit.DispatchResult,
) (bool, error) {
	switch audit.ClassifyDispatch(dispatched) {
	case audit.DispatchBufferBuildFailed:
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBuildForBufferFailed).
			String(logKeyAuditID, auditID).
			WithError(dispatched.BufferBuildErr).
			Log()
		return true, failAuditEventIfClosed(options, failClosed, dispatched.BufferBuildErr)
	case audit.DispatchImmediateBuildFailed:
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBuildImmediateFailed).
			String(logKeyAuditID, auditID).
			WithError(dispatched.ImmediateBuildErr).
			Log()
		return true, failAuditEventIfClosed(options, failClosed, dispatched.ImmediateBuildErr)
	case audit.DispatchBuffered, audit.DispatchRetrySucceeded:
		return true, nil
	default:
		return false, nil
	}
}

func handleAuditEventPersistOutcome(
	auditID string,
	options *AuditEventOptions,
	failClosed bool,
	dispatched audit.DispatchResult,
) error {
	createErr := dispatched.Persist.Err
	switch audit.ClassifyPersistLog(dispatched) {
	case audit.PersistLogDuplicate:
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Debug(LogEventStorageAuditDuplicateMergeSkippedPerformance).
			String(logKeyAuditID, auditID).
			String(logKeyEventType, options.EventType).
			String(logKeyTargetID, options.TargetID).
			String(logKeyTargetKind, options.TargetKind).
			Log()
		return nil
	case audit.PersistLogError:
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditCreateViaProviderFailed).
			String(logKeyAuditID, auditID).
			String(logKeyEventType, options.EventType).
			String(logKeyOperation, options.Operation).
			String(logKeyErrorDetail, createErr.Error()).
			WithError(createErr).
			Log()
	}
	if createErr != nil {
		if options != nil && options.OnError != nil {
			options.OnError(createErr)
		}
		if failClosed {
			return createErr
		}
	}
	return nil
}

// BuildAuditEventInstance builds a single audit event instance map from options without creating or buffering.
// Used by FlushPendingAuditEvents to build a batch for BulkCreate. storageProvider is used for ID generation.
