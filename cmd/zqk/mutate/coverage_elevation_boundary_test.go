package mutate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
)

type permissionCheckCall struct {
	op   string
	kind string
}

type stubPermissionMutateStorage struct {
	*stubMutateStorage
	checkFn func(secCtx *pkgctx.SecurityContext, operation string, kind string) error
}

func (s *stubPermissionMutateStorage) CheckPermission(secCtx *pkgctx.SecurityContext, operation string, kind string) error {
	if s.checkFn != nil {
		return s.checkFn(secCtx, operation, kind)
	}
	return nil
}

func TestMutateCoverageElevation_ParseAndRunFlagErrors(t *testing.T) {
	bareCmd := &cobra.Command{Use: "mutate"}

	_, err := parseMutateFlags(bareCmd)
	if err == nil {
		t.Fatal("expected parseMutateFlags to fail when flags are not registered")
	}

	if runErr := runMutate(bareCmd, nil); runErr == nil {
		t.Fatal("expected runMutate to propagate parseMutateFlags error")
	}
}

func TestMutateCoverageElevation_PreflightPermissionCheckerAllowedAndFallbackKind(t *testing.T) {
	ctx := context.Background()
	engine := mutation.NewTransactionEngine()
	engine.Seed("GOAL-PREFLIGHT-1", map[string]any{
		objects.FieldKeyID:    "GOAL-PREFLIGHT-1",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Preflight Goal",
	})
	engine.Seed("BLI-PREFLIGHT-2", map[string]any{
		objects.FieldKeyID:    "BLI-PREFLIGHT-2",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Preflight BLI",
	})
	engine.Seed("BLI-PREFLIGHT-3", map[string]any{
		objects.FieldKeyID:    "BLI-PREFLIGHT-3",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Preflight Delete Target",
	})

	var calls []permissionCheckCall
	var created, updated, deleted int
	st := &stubPermissionMutateStorage{
		stubMutateStorage: &stubMutateStorage{
			readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
				if id == "BLI-PREFLIGHT-2" {
					return map[string]any{objects.FieldKeyID: id, objects.FieldKeyKind: objects.KindBacklogItem}, nil
				}
				return nil, errors.New("not found")
			},
			createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
				created++
				return nil
			},
			updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
				updated++
				return nil
			},
			deleteFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ bool) error {
				deleted++
				return nil
			},
		},
		checkFn: func(_ *pkgctx.SecurityContext, op, kind string) error {
			calls = append(calls, permissionCheckCall{op: op, kind: kind})
			return nil
		},
	}

	proc := newProcessorWithStubStorage(t, st)
	receipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{
			{TargetID: "GOAL-SKIP", TargetKind: objects.KindGoal, Status: mutation.ReceiptStatusRolledBack, Action: mutation.ActionCreateNode},
			{TargetID: "GOAL-PREFLIGHT-1", TargetKind: "", Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionCreateNode},
			{TargetID: "BLI-PREFLIGHT-2", TargetKind: objects.KindBacklogItem, Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionUpdateNode},
			{TargetID: "BLI-PREFLIGHT-3", TargetKind: objects.KindBacklogItem, Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionRemoveEdge},
			{TargetID: "EDGE-IGNORED", TargetKind: objects.KindGoal, Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionAddEdge},
		},
	}

	if err := persistCommittedMutations(ctx, proc, engine, receipt); err != nil {
		t.Fatalf("persistCommittedMutations failed: %v", err)
	}
	want := []permissionCheckCall{
		{op: "write", kind: objects.KindGoal},
		{op: "write", kind: objects.KindBacklogItem},
		{op: "delete", kind: objects.KindBacklogItem},
	}
	if len(calls) != len(want) {
		t.Fatalf("preflight calls = %#v, want %#v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("preflight call[%d] = %#v, want %#v", i, calls[i], want[i])
		}
	}
	if created != 1 || updated != 1 || deleted != 1 {
		t.Fatalf("persistence counts = create:%d update:%d delete:%d, want 1/1/1", created, updated, deleted)
	}
}

func TestMutateCoverageElevation_PreflightPermissionDeniedPreventsPartialWrites(t *testing.T) {
	ctx := context.Background()
	engine := mutation.NewTransactionEngine()
	engine.Seed("GOAL-DENY-1", map[string]any{
		objects.FieldKeyID:    "GOAL-DENY-1",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Allowed First",
	})
	engine.Seed("BLI-DENY-2", map[string]any{
		objects.FieldKeyID:    "BLI-DENY-2",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Denied Second",
	})

	writes := 0
	st := &stubPermissionMutateStorage{
		stubMutateStorage: &stubMutateStorage{
			createFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
				writes++
				return nil
			},
			deleteFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ bool) error {
				writes++
				return nil
			},
		},
		checkFn: func(_ *pkgctx.SecurityContext, op, _ string) error {
			if op == "delete" {
				return errors.New("delete forbidden for role")
			}
			return nil
		},
	}

	proc := newProcessorWithStubStorage(t, st)
	receipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{
			{TargetID: "GOAL-DENY-1", TargetKind: objects.KindGoal, Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionCreateNode},
			{TargetID: "BLI-DENY-2", TargetKind: "", Status: mutation.ReceiptStatusCommitted, Action: mutation.ActionRemoveEdge},
		},
	}

	err := persistCommittedMutations(ctx, proc, engine, receipt)
	if err == nil || !strings.Contains(err.Error(), "permission denied for delete on backlog_item (BLI-DENY-2)") {
		t.Fatalf("expected preflight delete permission denied error, got %v", err)
	}
	if writes != 0 {
		t.Fatalf("expected 0 writes after preflight denial, got %d", writes)
	}
}

func TestMutateCoverageElevation_BreakGlassPreservesProvenanceOnUpdate(t *testing.T) {
	ctx := pkgctx.WithLifecycleBreakGlass(context.Background(), "emergency metadata repair audit approved")
	engine := mutation.NewTransactionEngine()
	engine.Seed("GOAL-BG-1", map[string]any{
		objects.FieldKeyID:    "GOAL-BG-1",
		objects.FieldKeyKind:  objects.KindGoal,
		objects.FieldKeyTitle: "Repaired Goal",
		"created_at":          "2026-01-01T00:00:00Z",
		"created_by":          "operator",
	})

	var captured map[string]any
	st := &stubMutateStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "GOAL-BG-1", objects.FieldKeyKind: objects.KindGoal}, nil
		},
		updateFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
			captured = updates
			return nil
		},
	}
	proc := newProcessorWithStubStorage(t, st)
	receipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{{
			TargetID:   "GOAL-BG-1",
			TargetKind: objects.KindGoal,
			Status:     mutation.ReceiptStatusCommitted,
			Action:     mutation.ActionUpdateNode,
		}},
	}

	if err := persistCommittedMutations(ctx, proc, engine, receipt); err != nil {
		t.Fatalf("break-glass update failed: %v", err)
	}
	if captured["created_at"] != "2026-01-01T00:00:00Z" || captured["created_by"] != "operator" {
		t.Fatalf("expected break-glass to preserve provenance fields, got %#v", captured)
	}
}
