package storage

import (
	"os"

	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"context"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// DurabilityFlushContext returns a timeout context for EnsureCLIObjectMutationVisible* calls.
// It is rooted at [context.Background] so a canceled CLI or HTTP request context cannot abort
// the write-behind drain / CAS flush after Create/Update has already succeeded.
func DurabilityFlushContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 45*time.Second) // Background: request-or-shutdown derived
}

// EnsureCLIObjectMutationVisible waits until the write-behind buffer is empty (so WAL-applied
// creates/updates/deletes have been written through to CAS/files) and flushes the per-project CAS
// index queue for the given kinds. Use after CLI object create/update/delete so a subsequent
// zqk process (e.g. `zqk object get`) sees the object immediately.
func (f *FileObjectStorage) EnsureCLIObjectMutationVisible(ctx context.Context, flushKinds []string) error {
	if f.projectRoot == emptyValue {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()

	buf := f.loadWriteBuffer()
	hadBufferedWork := buf != nil && buf.Len() > 0

	drainUntilEmpty := func() error {
		buf := f.loadWriteBuffer()
		if buf == nil {
			return nil
		}
		if buf.Len() == 0 {
			return nil
		}
		// Wake the worker once; subsequent wake-ups are not required because
		// WaitUntilEmpty is event-driven via the buffer's sync.Cond.
		if worker := f.loadWriteBehindWorker(); worker != nil {
			worker.Notify()
		}
		if err := buf.WaitUntilEmpty(ctx); err != nil {
			bufLen := buf.Len()
			return errfmt.Errorf(ConstStreamTimeoutWaitingForWriteBehindDrainBufferLenIntErr, bufLen, err)
		}
		return nil
	}

	// First drain: apply all WAL-buffered user ops (metrics, etc.).
	if err := drainUntilEmpty(); err != nil {
		return err
	}
	// Audit events deferred during write-behind apply are queued in memory; materialize them
	// (BulkCreate audit_event may enqueue more WAL work).
	FlushPendingAuditEvents(ctx, f.projectRoot, f, secCtx)
	// Second drain: apply audit_event creates from the flush above.
	buf = f.loadWriteBuffer()
	hadBufferedWork = hadBufferedWork || (buf != nil && buf.Len() > 0)
	if err := drainUntilEmpty(); err != nil {
		return err
	}

	// Buffer is empty, but worker might still be applying the very last item.
	// Skip cross-process WAL checkpoint wait when this process had nothing buffered
	// (e.g. CLI create with WithSkipWriteBehind already flushed CAS/index synchronously).
	// If the scheduler daemon is not running, there is no WAL processing worker to wait for,
	// so we bypass to prevent hanging.
	if hadBufferedWork && isSchedulerRunning(f.projectRoot) {
		waitTimeout := 15 * time.Second
		if ctx != nil {
			if dl, ok := ctx.Deadline(); ok {
				if remaining := time.Until(dl); remaining > 0 && remaining < waitTimeout {
					waitTimeout = remaining
				}
			}
		}
		if err := WaitForWALProcessingEventDriven(f.projectRoot, waitTimeout); err != nil {
			return err
		}
	}

	q := caspkg.GetListingIndexWriteQueueForProjectRoot(f.projectRoot)
	if len(flushKinds) == 0 {
		// Defense: callers that pass nil (historical promote/demote bug) still need CAS
		// index durable across process boundaries.
		if err := q.FlushAll(15 * time.Second); err != nil {
			return errfmt.Errorf(ConstStreamFailedToFlushAllCasIndexesVal, err)
		}
		if err := FlushPendingReverseReferenceIndexPersistForProject(f.projectRoot); err != nil {
			return errfmt.Errorf("flush reverse-reference index: %w", err)
		}
		return nil
	}
	for _, k := range flushKinds {
		if k == emptyValue {
			continue
		}
		if err := q.FlushKind(k, 15*time.Second); err != nil {
			return errfmt.Errorf(ConstStreamFlushCasIndexForKindQuoteErr, k, err)
		}
		// Stream-backed kinds do not use the CAS index for reads, but another process (or a fresh
		// in-memory snapshot) must see on-disk stream registry updates immediately after drain.
		if StreamStorageEnabledForKind(k) {
			InvalidateStreamRegistryCacheForKind(f.projectRoot, k)
		}
	}
	if err := FlushPendingReverseReferenceIndexPersistForProject(f.projectRoot); err != nil {
		return errfmt.Errorf("flush reverse-reference index: %w", err)
	}
	return nil
}

func unwrapProvidersForMutationFlush(provider ObjectStorageProvider, flushKinds []string) []ObjectStorageProvider {
	providersToFlush := []ObjectStorageProvider{provider}
	for i := 0; i < 10; i++ {
		var nextProviders []ObjectStorageProvider
		changed := false
		for _, p := range providersToFlush {
			if u, ok := p.(interface{ UnderlyingObjectStorageProvider() ObjectStorageProvider }); ok && u != nil {
				if inner := u.UnderlyingObjectStorageProvider(); inner != nil {
					nextProviders = append(nextProviders, inner)
					changed = true
					continue
				}
			}
			if u, ok := p.(interface{ Unwrap() ObjectStorageProvider }); ok && u != nil {
				if inner := u.Unwrap(); inner != nil {
					nextProviders = append(nextProviders, inner)
					changed = true
					continue
				}
			}
			switch v := p.(type) {
			case *BatchingObjectStorage:
				nextProviders = append(nextProviders, v.ObjectStorageProvider)
				changed = true
				continue
			case *HybridObjectStorage:
				nextProviders = append(nextProviders, v.GetPrimary(), v.GetSecondary())
				changed = true
				continue
			case *RoutingObjectStorage:
				factory := v.GetStorageFactory()
				for _, k := range flushKinds {
					if k != emptyValue {
						nextProviders = append(nextProviders, factory.GetStorageForKind(k))
					}
				}
				changed = true
				continue
			}
			nextProviders = append(nextProviders, p)
		}
		providersToFlush = nextProviders
		if !changed {
			break
		}
	}
	return providersToFlush
}

// EnsureCLIObjectMutationVisibleForProvider runs EnsureCLIObjectMutationVisible for *FileObjectStorage;
// otherwise falls back to WAL checkpoint stabilization and per-root CAS flush (best effort).
func EnsureCLIObjectMutationVisibleForProvider(ctx context.Context, provider ObjectStorageProvider, projectRoot string, flushKinds []string) error {
	if projectRoot == emptyValue {
		return nil
	}

	providersToFlush := unwrapProvidersForMutationFlush(provider, flushKinds)

	flushedFileStorage := false
	for _, p := range providersToFlush {
		if fs, ok := p.(*FileObjectStorage); ok && fs != nil {
			if err := fs.EnsureCLIObjectMutationVisible(ctx, flushKinds); err != nil {
				return err
			}
			flushedFileStorage = true
		}
	}
	if flushedFileStorage {
		return nil
	}

	// Cross-process / non-file backends: wait for WAL checkpoint progress without relying on
	// local in-memory write buffer state. If the scheduler daemon is not running, there is
	// no WAL processing worker to wait for, so we bypass to prevent hanging.
	if !isSchedulerRunning(projectRoot) {
		if err := FlushPendingReverseReferenceIndexPersistForProject(projectRoot); err != nil {
			return errfmt.Errorf("flush reverse-reference index: %w", err)
		}
		return nil
	}

	waitTimeout := 15 * time.Second
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			if remaining := time.Until(dl); remaining > 0 && remaining < waitTimeout {
				waitTimeout = remaining
			}
		}
	}
	if err := WaitForWALProcessingEventDriven(projectRoot, waitTimeout); err != nil {
		return err
	}
	for _, k := range flushKinds {
		if k == emptyValue {
			continue
		}
		if err := FlushListingIndexForProjectRoot(projectRoot, k); err != nil {
			return errfmt.Errorf(ConstStreamFlushCasIndexForKindQuoteErr, k, err)
		}
	}
	if err := postFlushDarwinCASVisibilityIfNeeded(ctx, projectRoot, flushKinds); err != nil {
		return err
	}
	if err := FlushPendingReverseReferenceIndexPersistForProject(projectRoot); err != nil {
		return errfmt.Errorf("flush reverse-reference index: %w", err)
	}
	return nil
}

func isSchedulerRunning(projectRoot string) bool {
	pidBytes, err := fileutil.ReadFile(filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerSubdir, "scheduler.pid"))
	if err != nil {
		return false
	}
	pidStr := strings.TrimSpace(string(pidBytes))
	if parts := strings.Split(pidStr, ":"); len(parts) > 0 {
		pidStr = parts[0]
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return false
	}
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}
