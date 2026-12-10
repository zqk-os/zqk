package mutate

import (
	"context"
	"testing"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestPersistCommittedMutations_EdgeBranches(t *testing.T) {
	tmpDir := t.TempDir()
	t.Cleanup(func() { _ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(tmpDir, nil)) })
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	cmd := NewMutateCmd()
	proc, err := cli.NewProcessor(cmd)
	if err != nil {
		t.Fatalf("cli.NewProcessor failed: %v", err)
	}
	t.Cleanup(func() { _ = proc.Close() })

	ctx := context.Background()
	executor := mutation.NewZQLExecutor(nil)
	engine := executor.Engine()

	// Seed one committed object in the engine via a real ZQL transaction so engine.Get succeeds.
	prog, err := mutation.ParseZQL(`
		BEGIN;
		LET $g = UPSERT goal {
			id: "GOAL-MUTATE-EDGE-001",
			title: "Mutate Edge Goal",
			status: "originated"
		};
		COMMIT;
	`)
	if err != nil {
		t.Fatalf("ParseZQL failed: %v", err)
	}
	if _, err := executor.Execute(ctx, prog); err != nil {
		t.Fatalf("executor.Execute failed: %v", err)
	}

	// 1. Non-committed receipt + missing TargetID + empty TargetKind fallback (CreateNode).
	receipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{
			{
				TargetID: "GOAL-SKIPPED",
				Status:   mutation.ReceiptStatusRolledBack,
				Action:   mutation.ActionCreateNode,
			},
			{
				TargetID: "GOAL-NOT-IN-ENGINE",
				Status:   mutation.ReceiptStatusCommitted,
				Action:   mutation.ActionCreateNode,
			},
			{
				TargetID:   "GOAL-MUTATE-EDGE-001",
				TargetKind: "", // forces fallback to data[objects.FieldKeyKind]
				Status:     mutation.ReceiptStatusCommitted,
				Action:     mutation.ActionCreateNode,
			},
		},
	}
	// On an uninitialized tempdir, Create fails and the fallback Update also returns an error.
	if err := persistCommittedMutations(ctx, proc, engine, receipt); err == nil {
		t.Fatal("expected persistCommittedMutations (create) error on uninitialized storage")
	}

	// 2. ActionRemoveEdge exercises the Delete path and its error return on missing node.
	deleteReceipt := &mutation.ZQLExecutionReceipt{
		Committed: true,
		Receipts: []mutation.DiagnosticReceipt{
			{
				TargetID:   "GOAL-MUTATE-EDGE-001",
				TargetKind: objects.KindGoal,
				Status:     mutation.ReceiptStatusCommitted,
				Action:     mutation.ActionRemoveEdge,
			},
		},
	}
	if err := persistCommittedMutations(ctx, proc, engine, deleteReceipt); err == nil {
		t.Fatal("expected error deleting non-existent node via ActionRemoveEdge")
	}
}
