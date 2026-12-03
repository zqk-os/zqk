package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/kernelcas"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func newDeadlineTestFileStorage(t *testing.T) *FileObjectStorage {
	t.Helper()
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
	return st
}

func TestUpdate_PreCommitExpiredContext_DoesNotPersist(t *testing.T) {
	st := newDeadlineTestFileStorage(t)

	secCtx := pkgctx.NewSystemSecurityContext()
	liveCtx := pkgctx.NewSystemContext()

	id := "BLI-DEADLINE-001"
	obj := map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyTitle:       "Original Title",
		objects.FieldKeyDescription: "Original description for deadline test",
		objects.FieldKeyStatus:      objects.ObjectStatusExploring,
	}
	if err := st.Create(liveCtx, secCtx, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}

	expiredCtx, cancel := context.WithDeadline(liveCtx, time.Now().Add(-time.Second))
	defer cancel()

	err := st.Update(expiredCtx, secCtx, id, map[string]any{
		objects.FieldKeyTitle: "Should Not Persist",
	})
	if err == nil {
		t.Fatal("expected error for pre-commit expired deadline context, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected error wrapping context.DeadlineExceeded, got: %v", err)
	}
	if !strings.Contains(err.Error(), "write was not applied") {
		t.Fatalf("expected error to state write was not applied, got: %v", err)
	}
	if strings.Contains(err.Error(), "shutdown in progress") {
		t.Fatalf("must not report misleading shutdown in progress for deadline expiry, got: %v", err)
	}

	got, readErr := st.Read(liveCtx, secCtx, id)
	if readErr != nil {
		t.Fatalf("Read after aborted update: %v", readErr)
	}
	if title, _ := got[objects.FieldKeyTitle].(string); title != "Original Title" {
		t.Fatalf("expected disk state to remain %q, got %q (failed-but-persisted bug)", "Original Title", title)
	}
}

func TestUpdate_PreCommitCanceledContext_DoesNotPersist(t *testing.T) {
	st := newDeadlineTestFileStorage(t)

	secCtx := pkgctx.NewSystemSecurityContext()
	liveCtx := pkgctx.NewSystemContext()

	id := "BLI-CANCEL-001"
	obj := map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyTitle:       "Original Title",
		objects.FieldKeyDescription: "Original description for cancel test",
		objects.FieldKeyStatus:      objects.ObjectStatusExploring,
	}
	if err := st.Create(liveCtx, secCtx, obj); err != nil {
		t.Fatalf("Create: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(liveCtx)
	cancel()

	err := st.Update(canceledCtx, secCtx, id, map[string]any{
		objects.FieldKeyTitle: "Should Not Persist",
	})
	if err == nil {
		t.Fatal("expected error for pre-commit canceled context, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected error wrapping context.Canceled, got: %v", err)
	}
	if !strings.Contains(err.Error(), "write was not applied") {
		t.Fatalf("expected error to state write was not applied, got: %v", err)
	}

	got, readErr := st.Read(liveCtx, secCtx, id)
	if readErr != nil {
		t.Fatalf("Read after aborted update: %v", readErr)
	}
	if title, _ := got[objects.FieldKeyTitle].(string); title != "Original Title" {
		t.Fatalf("expected disk state to remain %q, got %q", "Original Title", title)
	}
}

func TestCreate_PreCommitExpiredContext_DoesNotPersist(t *testing.T) {
	st := newDeadlineTestFileStorage(t)

	secCtx := pkgctx.NewSystemSecurityContext()
	liveCtx := pkgctx.NewSystemContext()
	expiredCtx, cancel := context.WithDeadline(liveCtx, time.Now().Add(-time.Second))
	defer cancel()

	id := "BLI-CREATE-EXPIRED-001"
	obj := map[string]any{
		objects.FieldKeyID:          id,
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyTitle:       "Must Not Persist",
		objects.FieldKeyDescription: "Must not persist when deadline expired",
		objects.FieldKeyStatus:      objects.ObjectStatusExploring,
	}

	err := st.Create(expiredCtx, secCtx, obj)
	if err == nil {
		t.Fatal("expected error for pre-commit expired context on Create, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected error wrapping context.DeadlineExceeded, got: %v", err)
	}
	if !strings.Contains(err.Error(), "write was not applied") {
		t.Fatalf("expected error to state write was not applied, got: %v", err)
	}

	exists, existsErr := st.Exists(liveCtx, secCtx, id)
	if existsErr == nil && exists {
		t.Fatalf("expected %s not to exist after pre-commit deadline expiry", id)
	}
}

func TestKernelCASRunUpdate_ContextExpiresDuringCommit_CompletesAtomically(t *testing.T) {
	ctx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	defer cancel()

	persisted := false
	err := kernelcas.RunUpdate(ctx, nil, &kernelcas.Mutation{
		Kind:   objects.KindGoal,
		ID:     "GOAL-ATOMIC-001",
		Intent: kernelcas.IntentUpdateFields,
		CommitFn: func(commitCtx context.Context) error {
			// Simulate command deadline firing while durable commit is executing.
			cancel()
			persisted = true
			return nil
		},
	})
	if err != nil {
		t.Fatalf("expected committed mutation to return nil even when caller ctx expires mid-commit, got: %v", err)
	}
	if !persisted {
		t.Fatal("expected CommitFn to execute and persist")
	}
}

type cancelDuringUpdateStorage struct {
	*mockProjectionProvider
	cancelFn func()
}

func (c *cancelDuringUpdateStorage) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if err := c.mockProjectionProvider.Update(ctx, secCtx, id, updates); err != nil {
		return err
	}
	// Simulate caller deadline expiring right as primary file write finishes.
	c.cancelFn()
	return nil
}

type ctxCheckingProjection struct {
	*mockProjectionProvider
	sawCanceledCtx bool
}

func (p *ctxCheckingProjection) Update(ctx context.Context, secCtx *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if ctx.Err() != nil {
		p.sawCanceledCtx = true
		return ctx.Err()
	}
	return p.mockProjectionProvider.Update(ctx, secCtx, id, updates)
}

func TestHybridStorage_ContextExpiresDuringPrimaryUpdate_CompletesAtomically(t *testing.T) {
	ctx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	defer cancel()

	secCtx := pkgctx.NewSystemSecurityContext()
	primaryMock := newMockProjectionProvider()
	secondaryMock := newMockProjectionProvider()

	id := "GOAL-HYBRID-ATOMIC-001"
	initial := map[string]any{
		objects.FieldKeyID:    id,
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Before",
	}
	_ = primaryMock.Create(ctx, secCtx, initial)
	_ = secondaryMock.Create(ctx, secCtx, initial)

	checkingSecondary := &ctxCheckingProjection{mockProjectionProvider: secondaryMock}
	hybrid := NewHybridObjectStorage(
		&cancelDuringUpdateStorage{mockProjectionProvider: primaryMock, cancelFn: cancel},
		checkingSecondary,
	)

	err := hybrid.Update(ctx, secCtx, id, map[string]any{objects.FieldKeyTitle: "After"})
	if err != nil {
		t.Fatalf("expected HybridObjectStorage.Update to complete atomically after primary persist, got: %v", err)
	}
	if checkingSecondary.sawCanceledCtx {
		t.Fatal("secondary sync must receive detached commit context after primary write succeeds")
	}
}
