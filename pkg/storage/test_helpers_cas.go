package storage

import (
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"

	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/wal"
)

const casFlushTimeout = 5 * time.Second

// FlushListingIndexForKind waits for all pending CAS index updates for a specific kind to be processed.
// Uses the global CAS queue; prefer FlushListingIndexForProjectRoot when using TestingFactory (per-project queue).
func FlushListingIndexForKind(kind string) error {
	writeQueue := caspkg.GetGlobalListingIndexWriteQueue()
	return writeQueue.FlushKind(kind, casFlushTimeout)
}

// FlushListingIndexForProjectRoot waits for pending CAS index updates for the given project root.
// Use this in tests that create storage via TestingFactory so the test's isolated queue is flushed.
func FlushListingIndexForProjectRoot(projectRoot, kind string) error {
	q := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot)
	return q.FlushKind(kind, casFlushTimeout)
}

// FlushAllListingIndexes waits for all pending listing-index updates across all kinds (global queue).
func FlushAllListingIndexes() error {
	writeQueue := caspkg.GetGlobalListingIndexWriteQueue()
	return writeQueue.FlushAll(casFlushTimeout)
}

// FlushAllListingIndexesForProjectRoot waits for all pending CAS index updates for the given project root (default timeout).
// Use in tests that use TestingFactory to allow temp dir cleanup without "directory not empty".
func FlushAllListingIndexesForProjectRoot(projectRoot string) error {
	return caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, casFlushTimeout)
}

// WaitForWALProcessing waits for write-behind operations to complete by checking if the WAL checkpoint stabilizes.
// This is useful in tests that need to wait for write-behind operations to complete after CLI commands.
// Returns error if checkpoint doesn't stabilize within timeout.
func WaitForWALProcessing(projectRoot string, timeout time.Duration) error {
	return wal.WaitForWALProcessingCheckpoint(projectRoot, timeout, 3, 100*time.Millisecond)
}

// FlushOrFail flushes the CAS index for a specific kind and project root, failing the test on error.
// Use this helper to reduce boilerplate in tests that need to wait for index updates.
func FlushOrFail(t testing.TB, projectRoot, kind string) {
	t.Helper()
	if err := FlushListingIndexForProjectRoot(projectRoot, kind); err != nil {
		t.Fatalf(ConstStreamFailedToFlushCasIndexForStrVal, kind, err)
	}
}

// defaultLeavePreliminaryStatus picks a non-preliminary status for membrane promote in tests.
// Create parks preliminary statuses on the draft plane; List/Count intentionally omit drafts.
// TRACK: draft-plane create / promote membrane.
func defaultLeavePreliminaryStatus(kind string) string {
	switch kind {
	case objects.KindCriteria, objects.KindMilestone:
		return objects.ObjectStatusInProgress
	case objects.KindDocEntry:
		return "review"
	case objects.KindBacklogItem:
		// Prefer roadmap over validated: exploring→validated requires problem/acceptance
		// preconditions that bare test objects do not satisfy.
		return "roadmap"
	}
	// Prefer first non-preliminary, non-terminal status; if the kind is terminal-only
	// after origin (e.g. audit_event pending→completed), allow the first terminal.
	if loader := objects.GetGlobalLifecycleLoader(); loader != nil {
		if lc, err := loader.LoadLifecycle(kind); err == nil && lc != nil {
			var terminalLeave string
			for _, s := range lc.Statuses {
				if s.Preliminary || s.System || s.Archive || s.Value == "" {
					continue
				}
				if !s.Terminal {
					return s.Value
				}
				if terminalLeave == "" {
					terminalLeave = s.Value
				}
			}
			if terminalLeave != "" {
				return terminalLeave
			}
		}
	}
	return objects.ObjectStatusInProgress
}

// DistinctLeaveStatusForTest picks a non-preliminary leave status after create.
// Preliminary intents (e.g. conceptual) promote to the kind default; non-preliminary
// intents (including post-originated exploring, #1348) stay as requested unless they
// collide with the kind default (e.g. roadmap on backlog_item), in which case they
// move one step further (in_progress) so GroupBy/filter tests keep distinct buckets.
func DistinctLeaveStatusForTest(kind, intended string) string {
	def := defaultLeavePreliminaryStatus(kind)
	if intended == "" || shouldUseObjectDraftPlane(kind, intended) {
		return def
	}
	if intended == def && kind == objects.KindBacklogItem {
		return objects.ObjectStatusInProgress
	}
	return intended
}

// CreateCASVisible creates obj then promotes off the draft plane so List/Count see it in CAS.
// leaveStatus empty → kind default (see defaultLeavePreliminaryStatus).
func CreateCASVisible(t testing.TB, fs ObjectStorageProvider, ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any, leaveStatus string) {
	t.Helper()
	id, _ := obj[objects.FieldKeyID].(string)
	kind, _ := obj[objects.FieldKeyKind].(string)
	if id == "" || kind == "" {
		t.Fatalf("CreateCASVisible: id and kind required")
	}
	if objects.GetString(obj, objects.FieldKeyDescription) == "" {
		obj[objects.FieldKeyDescription] = "Substantive test description for CAS visibility test harness."
	}
	if kind == objects.KindPriorityPlan && objects.GetString(obj, objects.FieldKeySourceFormat) == "" {
		obj[objects.FieldKeySourceFormat] = "manual"
	}
	if err := fs.Create(ctx, secCtx, obj); err != nil {
		t.Fatalf("CreateCASVisible Create %s: %v", id, err)
	}
	explicitLeave := leaveStatus != ""
	if leaveStatus == "" {
		leaveStatus = defaultLeavePreliminaryStatus(kind)
	}
	// Already CAS-visible (non-preliminary create path) — skip promote unless caller requested a specific target status.
	if f, ok := fs.(*FileObjectStorage); ok && !f.objectDraftPlaneExists(kind, id) {
		currentStatus := objects.GetString(obj, objects.FieldKeyStatus)
		if !explicitLeave || currentStatus == leaveStatus {
			t.Logf("CreateCASVisible %s: objectDraftPlaneExists is FALSE! Skipping promote!", id)
			// Keep caller map aligned with durable status.
			if currentStatus != "" {
				obj[objects.FieldKeyStatus] = currentStatus
			}
			return
		}
	}
	t.Logf("CreateCASVisible %s: Proceeding to promote!", id)

	// Promote may hit lifecycle transition preconditions (e.g. goal→active needs milestone_ref).
	// Tests use audited break-glass so CreateCASVisible stays a reliable CAS-visibility helper.
	// TRACK: draft-plane create / promote membrane.
	promoteCtx := pkgctx.WithLifecycleBreakGlass(ctx, "CreateCASVisible test promote off draft plane")
	promoteCtx = pkgctx.WithAllowCoreObjectDelete(promoteCtx)
	if err := fs.Update(promoteCtx, secCtx, id, map[string]any{objects.FieldKeyStatus: leaveStatus}); err != nil {
		t.Fatalf("CreateCASVisible promote %s → %s: %v", id, leaveStatus, err)
	}
	obj[objects.FieldKeyStatus] = leaveStatus
}

// EnsureCASVisibleRef creates and promotes obj when id is not yet readable (setup refs in CRUD tests).
func EnsureCASVisibleRef(t testing.TB, fs ObjectStorageProvider, ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any, leaveStatus string) {
	t.Helper()
	id, _ := obj[objects.FieldKeyID].(string)
	if id == "" {
		t.Fatalf("EnsureCASVisibleRef: id required")
	}
	if _, err := fs.Read(ctx, secCtx, id); err == nil {
		return
	}
	CreateCASVisible(t, fs, ctx, secCtx, obj, leaveStatus)
}

// FlushAllOrFail flushes all CAS indexes for a project root, failing the test on error.
// Use this helper to reduce boilerplate in tests that touch multiple kinds.
func FlushAllOrFail(t testing.TB, projectRoot string) {
	t.Helper()
	if err := FlushAllListingIndexesForProjectRoot(projectRoot); err != nil {
		t.Fatalf(ConstStreamFailedToFlushAllCasIndexesVal, err)
	}
}
