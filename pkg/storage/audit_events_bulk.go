package storage

import (
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"context"
	"sync"
	"sync/atomic"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage/audit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	pendingAuditEventsEnqueuedTotal atomic.Int64
	pendingAuditEventsFlushedTotal  atomic.Int64
)

// GetPendingAuditEventStats returns lifetime counters for enqueued and flushed pending audit events.
func GetPendingAuditEventStats() (enqueued, flushed int64) {
	return pendingAuditEventsEnqueuedTotal.Load(), pendingAuditEventsFlushedTotal.Load()
}

// WithDeferAuditEvents marks the context so create*AuditEvent enqueue instead of creating immediately.
// Caller must call FlushPendingAuditEvents at the end of the bulk operation.
func WithDeferAuditEvents(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = pkgctx.NewSystemContext()
	}
	return audit.WithDeferEvents(ctx)
}

// IsDeferAuditEvents returns true when ctx was marked with WithDeferAuditEvents.
func IsDeferAuditEvents(ctx context.Context) bool {
	return audit.HasDeferEvents(ctx)
}

// PendingAuditItem holds enough data to build one audit event at flush time.
type PendingAuditItem struct {
	ProjectRoot string
	SecCtx      *pkgctx.SecurityContext
	FileStorage *FileObjectStorage
	Options     *AuditEventOptions
}

var (
	pendingAuditMu   sync.Mutex
	pendingAuditList []PendingAuditItem
)

// EnqueuePendingAuditEvent appends an audit event to the pending queue (call when IsDeferAuditEvents).
func EnqueuePendingAuditEvent(item PendingAuditItem) {
	if item.Options == nil {
		return
	}
	pendingAuditEventsEnqueuedTotal.Add(1)
	pendingAuditMu.Lock()
	defer pendingAuditMu.Unlock()
	pendingAuditList = append(pendingAuditList, item)
}

// FlushPendingAuditEvents drains the pending queue for projectRoot, builds audit event instances,
// and persists them (using single-write batched stream append when stream-backed, otherwise BulkCreate
// with deferred CAS flush). Also flushes any deferred change journal entries for projectRoot.
// Safe to call with no pending events.
func FlushPendingAuditEvents(ctx context.Context, projectRoot string, storageProvider ObjectStorageProvider, secCtx *pkgctx.SecurityContext) {
	if storageProvider == nil || projectRoot == emptyValue {
		return
	}
	defer func() {
		if err := FlushObjectIDCachePending(projectRoot); err != nil {
			logging.LogSwallowedError(err)
		}
	}()
	defer FlushPendingChangeJournalEntries(ctx, projectRoot, storageProvider, secCtx)

	pendingAuditMu.Lock()
	// Drain items for this project
	var batch []PendingAuditItem
	var rest []PendingAuditItem
	for _, item := range pendingAuditList {
		if item.ProjectRoot == projectRoot {
			batch = append(batch, item)
		} else {
			rest = append(rest, item)
		}
	}
	pendingAuditList = rest
	pendingAuditMu.Unlock()

	if len(batch) == 0 {
		return
	}
	pendingAuditEventsFlushedTotal.Add(int64(len(batch)))

	// Build instances (single batched sequence allocation)
	instances := buildPendingAuditInstances(ctx, projectRoot, batch, storageProvider)
	if len(instances) == 0 {
		return
	}
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}

	if StreamStorageEnabledForKind(objects.KindAuditEvent) {
		if fos := UnwrapToFileObjectStorage(storageProvider); fos != nil {
			if err := fos.writeStreamBatchDirect(objects.KindAuditEvent, instances); err == nil {
				return
			} else {
				logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
				StorageLog(logger).Warn(LogEventStorageAuditBulkCreatePendingFailed).
					Int(FieldKeyCount, len(instances)).
					WithError(err).
					Log()
				return
			}
		}
	}

	bulkCtx := WithBulkCreateDeferFlush(pkgctx.WithPromoteOnCreate(ctx))
	if _, err := storageProvider.BulkCreate(bulkCtx, secCtx, instances); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(LogEventStorageAuditBulkCreatePendingFailed).
			Int(FieldKeyCount, len(instances)).
			WithError(err).
			Log()
		return
	}
	// Flush CAS index for audit_event so they are visible
	queue := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot)
	const flushTimeout = 5 * time.Second
	if err := queue.FlushKind(objects.KindAuditEvent, flushTimeout); err != nil {
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		StorageLog(logger).Warn(ErrMsgFlushCASIndex).
			String(FieldKeyProjectRoot, projectRoot).
			WithError(err).
			Log()
	}
}

// writeStreamBatchDirect appends a batch of stream-backed objects in one segment write and one
// registry write, updating in-memory stream locations and high-volume event cache.
func (f *FileObjectStorage) writeStreamBatchDirect(kind string, instances []map[string]any) error {
	if f == nil || len(instances) == 0 {
		return nil
	}
	if err := f.CheckTestRepoWriteGuard(); err != nil {
		return err
	}
	now := time.Now().UTC()
	records := make([]StreamBatchRecord, 0, len(instances))
	for _, obj := range instances {
		id := objects.GetString(obj, objects.FieldKeyID)
		if id == emptyValue {
			continue
		}
		if f.getStreamLocation(id, kind) != emptyValue {
			continue
		}
		createdAt := now
		if s := objects.GetString(obj, objects.FieldKeyCreatedAt); s != emptyValue {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				createdAt = t
			}
		}
		records = append(records, StreamBatchRecord{
			ID:        id,
			Obj:       obj,
			CreatedAt: createdAt,
		})
	}
	if len(records) == 0 {
		return nil
	}

	results, err := AppendBatchToStream(f.projectRoot, kind, records)
	if err != nil {
		return err
	}

	locEntries := make([]StreamLocationEntry, 0, len(results))
	cache := GetGlobalHighVolumeEventCache()
	segMtimes := make(map[string]time.Time, 1)
	for i, res := range results {
		loc := FormatStreamLocation(res.SegmentPath, res.Offset)
		f.setStreamLocation(res.ID, kind, loc)
		locEntries = append(locEntries, StreamLocationEntry{ID: res.ID, Loc: loc})
		if cache != nil {
			mtime, ok := segMtimes[res.SegmentPath]
			if !ok {
				mtime = now
				if info, statErr := fileutil.Stat(res.SegmentPath); statErr == nil {
					mtime = info.ModTime()
				}
				segMtimes[res.SegmentPath] = mtime
			}
			obj := records[i].Obj
			eventType, _ := obj[objects.FieldKeyEventType].(string)
			status, _ := obj[objects.FieldKeyStatus].(string)
			cache.Set(&HighVolumeEventCacheEntry{
				ID:        res.ID,
				Kind:      kind,
				CreatedAt: records[i].CreatedAt,
				EventType: eventType,
				Status:    status,
				FilePath:  loc,
				MTime:     mtime,
				Exists:    true,
			})
		}
	}
	if regErr := BatchAppendStreamLocationsToRegistry(f.projectRoot, kind, locEntries); regErr != nil && !IsExpectedMissingErr(regErr) {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, regErr).Log()
	}
	f.InvalidateCachesForKind(kind)
	return nil
}

// buildPendingAuditInstances builds one audit event instance per item using a single batched
// sequence allocation instead of N separate sequence-file fsyncs.
func buildPendingAuditInstances(ctx context.Context, projectRoot string, batch []PendingAuditItem, storageProvider ObjectStorageProvider) []map[string]any {
	if len(batch) == 0 {
		return nil
	}
	now := time.Now().UTC()
	auditDir := audit.MonthlyDir(projectRoot, now)
	if err := fileutil.MkdirAll(auditDir, paths.DirPerm755); err == nil {
		idProvider := storageProvider
		if idProvider == nil && batch[0].FileStorage != nil {
			idProvider = batch[0].FileStorage
		}
		generator := GetAuditIDGenerator(ctx, auditDir, idProvider)
		if ids, genErr := generator.GenerateBatchIDs(len(batch)); genErr == nil && len(ids) == len(batch) {
			allowedTypes := getAllowedAuditEventTypes()
			fallbackType := getAuditEventTypeFallback()
			instances := make([]map[string]any, 0, len(batch))
			for i := range batch {
				item := &batch[i]
				if item.Options == nil {
					continue
				}
				inst, err := audit.BuildEventMap(ids[i], item.ProjectRoot, item.SecCtx, item.Options, now, allowedTypes, fallbackType)
				if err != nil {
					logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
					StorageLog(logger).Debug(LogEventStorageAuditBulkBuildPendingFailedDebug).
						Int("index", i).
						WithError(err).
						Log()
					continue
				}
				if inst != nil {
					instances = append(instances, inst)
				}
			}
			return instances
		}
	}

	var instances []map[string]any
	for i := range batch {
		item := &batch[i]
		inst, err := BuildAuditEventInstance(ctx, item.ProjectRoot, item.SecCtx, item.Options, item.FileStorage)
		if err != nil {
			logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
			StorageLog(logger).Debug(LogEventStorageAuditBulkBuildPendingFailedDebug).
				Int("index", i).
				WithError(err).
				Log()
			continue
		}
		if inst != nil {
			instances = append(instances, inst)
		}
	}
	return instances
}
