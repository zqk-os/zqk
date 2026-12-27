package system

import (
	stdcontext "context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation"
)

// cov85PrepareEnqueueProject returns an isolated project whose teardown joins incremental
// validation jobs, and drops the cached enqueue validation context for the root afterwards.
func cov85PrepareEnqueueProject(t *testing.T) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	root := proj.Root
	t.Cleanup(func() {
		asyncValidationContextCacheMu.Lock()
		delete(asyncValidationContextCache, root)
		asyncValidationContextCacheMu.Unlock()
	})
	t.Cleanup(func() {
		ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 45*time.Second)
		defer cancel()
		if err := WaitIncrementalValidationForProject(ctx, root); err != nil {
			t.Errorf("join incremental validation: %v", err)
		}
		if err := WaitProjectCacheBackgroundWork(ctx, root); err != nil {
			t.Errorf("join object-id cache background work: %v", err)
		}
	})
	return root
}

func cov85CriteriaYAML(id string) string {
	return "id: " + id + "\nkind: criteria\nschema_version: \"" + objects.DefaultSchemaVersion +
		"\"\nstatus: not_started\ntitle: Cov85 enqueue validation criterion\n"
}

func TestCov85CheckEnqueueValidationCore_ValidatesObjectAtCanonicalPath(t *testing.T) {
	root := cov85PrepareEnqueueProject(t)
	const id = "CRIT-COV85-ENQ-1"
	testkit.WriteTestObjectStandalone(t, root, cov85CriteriaYAML(id))
	validation.InvalidateObjectsInGlobalValidationCache(root, []string{id})

	if err := enqueueValidationForObjectCore(root, id, objects.KindCriteria, ""); err != nil {
		t.Fatalf("enqueueValidationForObjectCore: %v", err)
	}
	state, ok := validation.SharedValidationStateCache(root).Get(id)
	if !ok || state == nil || state.ObjectKind != objects.KindCriteria {
		t.Fatalf("incremental validation did not repopulate the shared cache for %s: ok=%v state=%+v", id, ok, state)
	}
	if err := enqueueValidationForObjectCore(root, "CRIT-COV85-ABSENT", objects.KindCriteria, ""); err != nil {
		t.Fatalf("missing object must be best-effort nil, got %v", err)
	}
	if err := enqueueValidationForObjectCore(root, "", "", ""); err != nil {
		t.Fatalf("empty object id must be best-effort nil, got %v", err)
	}
	if buildMinimalAsyncValidationContextForEnqueue(root) == nil {
		t.Fatal("expected cached enqueue validation context for the project root")
	}
}

func TestCov85CheckInvalidateValidationCache_UpdateEnqueuesJoinableValidation(t *testing.T) {
	root := cov85PrepareEnqueueProject(t)
	prevSkip := filecas.GetSkipIndexUpdateWait()
	filecas.SetSkipIndexUpdateWait(false)
	t.Cleanup(func() { filecas.SetSkipIndexUpdateWait(prevSkip) })

	const id = "CRIT-COV85-ENQ-2"
	path := testkit.WriteTestObjectStandalone(t, root, cov85CriteriaYAML(id))

	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{
		Operation: pkgctx.CacheOperationInvalidateAndUpdate,
		OldID:     id,
		NewID:     id,
		Kind:      objects.KindCriteria,
		FilePath:  path,
	})
	InvalidateValidationCacheForCacheContext(root, &pkgctx.CacheContext{
		Operation: pkgctx.CacheOperationInvalidate,
		OldID:     "CRIT-COV85-GONE",
	})

	ctx, cancel := stdcontext.WithTimeout(stdcontext.Background(), 45*time.Second)
	defer cancel()
	if err := WaitIncrementalValidationForProject(ctx, root); err != nil {
		t.Fatalf("incremental validation for %s did not finish: %v", id, err)
	}
}
