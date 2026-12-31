package mutation_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/mutation"
)

func seedTestNode(t *testing.T, engine *mutation.TransactionEngine, id, kind string, extra map[string]any) {
	t.Helper()
	obj := map[string]any{
		"id":     id,
		"kind":   kind,
		"status": "originated",
	}
	for k, v := range extra {
		obj[k] = v
	}
	engine.Seed(id, obj)
}

func TestZQL_AppendAndRemove_TableAndIdempotency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name         string
		initialRefs  []any
		script       string
		wantRefs     []any
		wantErr      bool
		wantErrMatch string
		dryRun       bool
	}{
		{
			name:        "append_preserves_order_and_deduplicates",
			initialRefs: []any{"REQ-1", "REQ-2"},
			script: `
				BEGIN;
				APPEND backlog_item ID "BLI-1" { requirement_refs: ["REQ-2", "REQ-3", "REQ-3", "REQ-4"] };
				COMMIT;
			`,
			wantRefs: []any{"REQ-1", "REQ-2", "REQ-3", "REQ-4"},
		},
		{
			name:        "append_single_string_and_idempotent_repeat",
			initialRefs: []any{"REQ-1"},
			script: `
				BEGIN;
				APPEND backlog_item "BLI-1" { requirement_refs: "REQ-2" };
				APPEND backlog_item "BLI-1" { requirement_refs: "REQ-2" };
				COMMIT;
			`,
			wantRefs: []any{"REQ-1", "REQ-2"},
		},
		{
			name:        "remove_preserves_order_and_is_idempotent",
			initialRefs: []any{"REQ-1", "REQ-2", "REQ-3", "REQ-4"},
			script: `
				BEGIN;
				REMOVE backlog_item ID "BLI-1" { requirement_refs: ["REQ-2", "REQ-999"] };
				REMOVE backlog_item ID "BLI-1" { requirement_refs: "REQ-2" };
				COMMIT;
			`,
			wantRefs: []any{"REQ-1", "REQ-3", "REQ-4"},
		},
		{
			name:        "append_dry_run_does_not_mutate_store",
			initialRefs: []any{"REQ-1"},
			script: `
				BEGIN TRANSACTION ISOLATION LEVEL dry_run;
				APPEND backlog_item ID "BLI-1" { requirement_refs: ["REQ-2"] };
				COMMIT;
			`,
			wantRefs: []any{"REQ-1"},
			dryRun:   true,
		},
		{
			name:         "negative_nil_operand",
			initialRefs:  []any{"REQ-1"},
			script:       `BEGIN; APPEND backlog_item ID "BLI-1" { requirement_refs: null }; COMMIT;`,
			wantErr:      true,
			wantErrMatch: "type_mismatch",
		},
		{
			name:         "negative_mixed_types",
			initialRefs:  []any{"REQ-1"},
			script:       `BEGIN; APPEND backlog_item ID "BLI-1" { requirement_refs: ["REQ-2", 42] }; COMMIT;`,
			wantErr:      true,
			wantErrMatch: "reference_type_mismatch",
		},
		{
			name:         "negative_non_ref_field",
			initialRefs:  []any{"REQ-1"},
			script:       `BEGIN; APPEND backlog_item ID "BLI-1" { title: ["nope"] }; COMMIT;`,
			wantErr:      true,
			wantErrMatch: "invalid_field_target",
		},
		{
			name:         "negative_missing_target_node",
			initialRefs:  []any{"REQ-1"},
			script:       `BEGIN; APPEND backlog_item ID "BLI-MISSING" { requirement_refs: ["REQ-2"] }; COMMIT;`,
			wantErr:      true,
			wantErrMatch: "not found",
		},
		{
			name:         "negative_invalid_ref_id",
			initialRefs:  []any{"REQ-1"},
			script:       `BEGIN; REMOVE backlog_item ID "BLI-1" { requirement_refs: ["../bad"] }; COMMIT;`,
			wantErr:      true,
			wantErrMatch: "invalid_reference_id",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine := mutation.NewTransactionEngine()
			seedTestNode(t, engine, "BLI-1", "backlog_item", map[string]any{
				"title":            "Test BLI",
				"requirement_refs": tc.initialRefs,
			})
			exec := mutation.NewZQLExecutor(engine)
			prog, err := mutation.ParseZQL(tc.script)
			require.NoError(t, err)

			rec, execErr := exec.Execute(ctx, prog)
			if tc.wantErr {
				require.Error(t, execErr)
				if tc.wantErrMatch != "" {
					require.Contains(t, execErr.Error(), tc.wantErrMatch)
				}
				return
			}
			require.NoError(t, execErr)
			require.True(t, rec.Committed)
			if tc.dryRun {
				require.Equal(t, mutation.ReceiptStatusDryRunValidated, rec.Receipts[0].Status)
			}
			got, ok := engine.Get(ctx, "BLI-1")
			require.True(t, ok)
			require.Equal(t, tc.wantRefs, got["requirement_refs"])
		})
	}
}

func TestZQL_AppendAndRemove_ConcurrentInterleaving(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine := mutation.NewTransactionEngine()
	seedTestNode(t, engine, "BLI-CONC", "backlog_item", map[string]any{
		"title":            "Concurrent BLI",
		"requirement_refs": []any{"REQ-0"},
	})

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 1; i <= workers; i++ {
		i := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("zql-append-concurrent", "concurrent APPEND interleaving test").StartSimple(func() {
			defer wg.Done()
			exec := mutation.NewZQLExecutor(engine)
			script := fmt.Sprintf(`BEGIN; APPEND backlog_item ID "BLI-CONC" { requirement_refs: ["REQ-%d"] }; COMMIT;`, i)
			prog, err := mutation.ParseZQL(script)
			if err != nil {
				errs <- err
				return
			}
			if _, err := exec.Execute(ctx, prog); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	got, ok := engine.Get(ctx, "BLI-CONC")
	require.True(t, ok)
	refs, ok := got["requirement_refs"].([]any)
	require.True(t, ok)
	// REQ-0 plus all 12 concurrent appends — zero clobbered writes
	require.Len(t, refs, workers+1)
	require.Equal(t, "REQ-0", refs[0])
}

func TestZQL_MatchWhereSet_TableEmptyAndAtomicRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	seedSet := func(t *testing.T) *mutation.TransactionEngine {
		t.Helper()
		engine := mutation.NewTransactionEngine()
		seedTestNode(t, engine, "BLI-M1", "backlog_item", map[string]any{
			"title":             "Match 1",
			"priority_tier":     "P2",
			"priority_plan_ref": "PRI-10",
		})
		seedTestNode(t, engine, "BLI-M2", "backlog_item", map[string]any{
			"title":             "Match 2",
			"priority_tier":     "P2",
			"priority_plan_ref": "PRI-10",
		})
		seedTestNode(t, engine, "BLI-M3", "backlog_item", map[string]any{
			"title":             "No Match",
			"priority_tier":     "P0",
			"priority_plan_ref": "PRI-20",
		})
		return engine
	}

	t.Run("bulk_set_and_dry_run_receipts", func(t *testing.T) {
		t.Parallel()
		engine := seedSet(t)
		exec := mutation.NewZQLExecutor(engine)
		script := `
			BEGIN TRANSACTION ISOLATION LEVEL dry_run;
			MATCH (b:backlog_item) WHERE b.priority_tier = "P2" SET { priority_tier: "P1" };
			COMMIT;
		`
		prog, err := mutation.ParseZQL(script)
		require.NoError(t, err)
		rec, err := exec.Execute(ctx, prog)
		require.NoError(t, err)
		require.True(t, rec.Committed)
		require.Len(t, rec.Receipts, 2)
		for _, r := range rec.Receipts {
			require.Equal(t, mutation.ReceiptStatusDryRunValidated, r.Status)
		}
		// Store unchanged on dry-run
		m1, _ := engine.Get(ctx, "BLI-M1")
		require.Equal(t, "P2", m1["priority_tier"])

		// Commit mode mutates both matching targets and leaves M3 untouched
		commitScript := `
			BEGIN;
			LET $plan = { id: "PRI-10" };
			MATCH (b:backlog_item) WHERE b.priority_plan_ref = $plan.id SET b.priority_tier = "P1";
			COMMIT;
		`
		commitProg, err := mutation.ParseZQL(commitScript)
		require.NoError(t, err)
		commitRec, err := exec.Execute(ctx, commitProg)
		require.NoError(t, err)
		require.True(t, commitRec.Committed)
		require.Len(t, commitRec.Receipts, 2)
		m1, _ = engine.Get(ctx, "BLI-M1")
		m2, _ := engine.Get(ctx, "BLI-M2")
		m3, _ := engine.Get(ctx, "BLI-M3")
		require.Equal(t, "P1", m1["priority_tier"])
		require.Equal(t, "P1", m2["priority_tier"])
		require.Equal(t, "P0", m3["priority_tier"])
	})

	t.Run("empty_match_succeeds_with_zero_receipts", func(t *testing.T) {
		t.Parallel()
		engine := seedSet(t)
		exec := mutation.NewZQLExecutor(engine)
		prog, err := mutation.ParseZQL(`BEGIN; MATCH (b:backlog_item) WHERE b.priority_tier = "P5" SET { priority_tier: "P1" }; COMMIT;`)
		require.NoError(t, err)
		rec, err := exec.Execute(ctx, prog)
		require.NoError(t, err)
		require.True(t, rec.Committed)
		require.Empty(t, rec.Receipts)
	})

	t.Run("atomic_rollback_on_one_failing_target", func(t *testing.T) {
		t.Parallel()
		engine := seedSet(t)
		// BLI-M1 is originated (originated -> planned is valid), while BLI-M2 is archived (archived -> planned is invalid).
		seedTestNode(t, engine, "BLI-M2", "backlog_item", map[string]any{
			"title":             "Match 2",
			"priority_tier":     "P2",
			"priority_plan_ref": "PRI-10",
			"status":            "archived",
		})
		exec := mutation.NewZQLExecutor(engine)
		prog, err := mutation.ParseZQL(`BEGIN; MATCH (b:backlog_item) WHERE b.priority_tier = "P2" SET b { status: "planned" }; COMMIT;`)
		require.NoError(t, err)
		rec, err := exec.Execute(ctx, prog)
		require.Error(t, err)
		require.False(t, rec.Committed)
		// BLI-M1 must remain in originated (rolled back atomically)
		m1, _ := engine.Get(ctx, "BLI-M1")
		require.Equal(t, "originated", m1["status"])
	})

	t.Run("negative_malformed_match_syntax", func(t *testing.T) {
		t.Parallel()
		_, err := mutation.ParseZQL(`BEGIN; MATCH (b:backlog_item) WHERE b.priority_tier = "P2"; COMMIT;`)
		require.Error(t, err)
		require.Contains(t, err.Error(), mutation.ErrCodeZQLSyntaxError)
	})
}

func TestZQL_Promote_MultiHopAndBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("multi_hop_promote_commit_and_dry_run", func(t *testing.T) {
		t.Parallel()
		engine := mutation.NewTransactionEngine()
		seedTestNode(t, engine, "BLI-P1", "backlog_item", map[string]any{
			"title":  "Promote BLI",
			"status": "originated",
		})
		exec := mutation.NewZQLExecutor(engine)

		dryProg, err := mutation.ParseZQL(`BEGIN TRANSACTION ISOLATION LEVEL dry_run; PROMOTE "BLI-P1" TO in_progress; COMMIT;`)
		require.NoError(t, err)
		dryRec, err := exec.Execute(ctx, dryProg)
		require.NoError(t, err)
		require.True(t, dryRec.Committed)
		require.GreaterOrEqual(t, len(dryRec.Receipts), 2)
		for _, r := range dryRec.Receipts {
			require.Equal(t, mutation.ReceiptStatusDryRunValidated, r.Status)
		}
		got, _ := engine.Get(ctx, "BLI-P1")
		require.Equal(t, "originated", got["status"])

		commitProg, err := mutation.ParseZQL(`BEGIN; PROMOTE BLI-P1 TO in_progress; COMMIT;`)
		require.NoError(t, err)
		commitRec, err := exec.Execute(ctx, commitProg)
		require.NoError(t, err)
		require.True(t, commitRec.Committed)
		require.GreaterOrEqual(t, len(commitRec.Receipts), 2)
		got, _ = engine.Get(ctx, "BLI-P1")
		require.Equal(t, "in_progress", got["status"])
	})

	t.Run("negative_invalid_target_status_and_missing_node", func(t *testing.T) {
		t.Parallel()
		engine := mutation.NewTransactionEngine()
		seedTestNode(t, engine, "BLI-P2", "backlog_item", map[string]any{
			"title":  "Promote BLI",
			"status": "originated",
		})
		exec := mutation.NewZQLExecutor(engine)

		badStatusProg, err := mutation.ParseZQL(`BEGIN; PROMOTE "BLI-P2" TO nonexistent_status; COMMIT;`)
		require.NoError(t, err)
		_, err = exec.Execute(ctx, badStatusProg)
		require.Error(t, err)
		require.Contains(t, err.Error(), "invalid target status")

		missingProg, err := mutation.ParseZQL(`BEGIN; PROMOTE "BLI-MISSING" TO in_progress; COMMIT;`)
		require.NoError(t, err)
		_, err = exec.Execute(ctx, missingProg)
		require.Error(t, err)
		require.Contains(t, err.Error(), "not found")
	})
}

func TestZQL_RelatedObjectRefs_UpsertAppendAndValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine := mutation.NewTransactionEngine()
	exec := mutation.NewZQLExecutor(engine)

	// UPSERT with related_object_refs succeeds
	upsertProg, err := mutation.ParseZQL(`
		BEGIN;
		UPSERT priority_plan ID "PRI-REL-1" {
			title: "Related Object Refs Plan",
			description: "Plan testing related_object_refs parity",
			related_object_refs: ["GOAL-1"]
		};
		APPEND priority_plan ID "PRI-REL-1" {
			related_object_refs: ["REQ-1", "GOAL-1"]
		};
		COMMIT;
	`)
	require.NoError(t, err)
	rec, err := exec.Execute(ctx, upsertProg)
	require.NoError(t, err)
	require.True(t, rec.Committed)

	got, ok := engine.Get(ctx, "PRI-REL-1")
	require.True(t, ok)
	require.Equal(t, []any{"GOAL-1", "REQ-1"}, got["related_object_refs"])

	// Invalid ref ID in related_object_refs is still rejected
	badProg, err := mutation.ParseZQL(`
		BEGIN;
		APPEND priority_plan ID "PRI-REL-1" { related_object_refs: ["../escape"] };
		COMMIT;
	`)
	require.NoError(t, err)
	_, err = exec.Execute(ctx, badProg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid_reference_id")
}
