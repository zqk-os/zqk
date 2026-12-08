package storage

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestFileObjectStorage_ConcurrentUpdate_NoLostWrites_Issue1912(t *testing.T) {
	st := newDeadlineTestFileStorage(t)

	secCtx := pkgctx.NewSystemSecurityContext()
	baseCtx := pkgctx.WithRelaxedValidation(pkgctx.NewSystemContext(), true)

	id := "GOAL-1912-CONCURRENT-001"
	obj := map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Concurrent Update Probe Goal",
		objects.FieldKeyDescription: "A goal used to verify concurrent updates never silently lose writes.",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}
	if err := st.Create(baseCtx, secCtx, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	start := make(chan struct{})

	for i := 1; i <= workers; i++ {
		i := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_issue_1912_worker", "concurrent update worker").StartSimple(func() {
			defer wg.Done()
			<-start
			key := fmt.Sprintf("p_%d", i)
			if err := st.Update(baseCtx, secCtx, id, map[string]any{key: fmt.Sprintf("%d", i)}); err != nil {
				errs <- fmt.Errorf("worker %d update: %w", i, err)
			}
		})
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	got, err := st.Read(baseCtx, secCtx, id)
	if err != nil {
		t.Fatalf("Read after concurrent updates: %v", err)
	}
	missing := 0
	for i := 1; i <= workers; i++ {
		key := fmt.Sprintf("p_%d", i)
		if got[key] != fmt.Sprintf("%d", i) {
			missing++
			t.Errorf("lost write for %s: got=%v want=%d", key, got[key], i)
		}
	}
	if missing > 0 {
		t.Fatalf("lost %d of %d concurrent updates", missing, workers)
	}
}

func TestIssue1912HelperProcess(t *testing.T) {
	root := os.Getenv("ZQK_ISSUE_1912_ROOT")
	id := os.Getenv("ZQK_ISSUE_1912_ID")
	idx := os.Getenv("ZQK_ISSUE_1912_IDX")
	if root == "" || id == "" || idx == "" {
		return
	}
	st, err := NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("helper NewFileObjectStorage: %v", err)
	}
	defer func() { _ = st.Shutdown(context.Background()) }()

	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.WithRelaxedValidation(pkgctx.NewSystemContext(), true)
	key := "p_" + idx
	if err := st.Update(ctx, secCtx, id, map[string]any{key: idx}); err != nil {
		t.Fatalf("helper Update(%s=%s): %v", key, idx, err)
	}
}

func TestFileObjectStorage_CrossProcessConcurrentUpdate_Issue1912(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)
	t.Cleanup(func() {
		_ = RunProjectTestTeardown(TempProjectTeardown(tmpDir, nil))
	})
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, tmpDir)

	st, err := NewFileObjectStorage(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorage: %v", err)
	}
	t.Cleanup(func() { _ = st.Shutdown(context.Background()) })

	secCtx := pkgctx.NewSystemSecurityContext()
	baseCtx := pkgctx.WithRelaxedValidation(pkgctx.NewSystemContext(), true)

	id := "GOAL-1912-CROSSPROC-001"
	obj := map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Cross-Process Concurrent Update Probe Goal",
		objects.FieldKeyDescription: "A goal used to verify cross-process concurrent updates never silently lose writes.",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}
	if err := st.Create(baseCtx, secCtx, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	const procs = 6
	var wg sync.WaitGroup
	errs := make(chan error, procs)
	start := make(chan struct{})

	for i := 1; i <= procs; i++ {
		i := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_issue_1912_proc", "cross-process update launcher").StartSimple(func() {
			defer wg.Done()
			<-start
			cmdCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			cmd := execwrap.CommandContext(cmdCtx, exe, "-test.run=^TestIssue1912HelperProcess$")
			cmd.Env = append(os.Environ(),
				zqkenv.TestRoot().Name()+"="+tmpDir,
				"ZQK_ISSUE_1912_ROOT="+tmpDir,
				"ZQK_ISSUE_1912_ID="+id,
				fmt.Sprintf("ZQK_ISSUE_1912_IDX=%d", i),
			)
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				errs <- fmt.Errorf("child %d failed: %v\n%s", i, runErr, string(out))
			}
		})
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	// Open a fresh storage instance to read from disk without any stale in-memory state.
	verifySt, err := NewFileObjectStorage(tmpDir)
	if err != nil {
		t.Fatalf("verify NewFileObjectStorage: %v", err)
	}
	defer func() { _ = verifySt.Shutdown(context.Background()) }()

	got, err := verifySt.Read(baseCtx, secCtx, id)
	if err != nil {
		t.Fatalf("Read after cross-process updates: %v", err)
	}
	missing := 0
	for i := 1; i <= procs; i++ {
		key := fmt.Sprintf("p_%d", i)
		if got[key] != fmt.Sprintf("%d", i) {
			missing++
			t.Errorf("lost cross-process write for %s: got=%v want=%d", key, got[key], i)
		}
	}
	if missing > 0 {
		t.Fatalf("lost %d of %d cross-process concurrent updates", missing, procs)
	}
}
