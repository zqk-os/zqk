package mutation

import (
	"context"
	"strings"
	"testing"
)

func TestZQLExecutor_RequiresCommitAndRejectsNestedBegin_Issue1971(t *testing.T) {
	t.Parallel()

	// 1. BEGIN without COMMIT must fail and persist nothing.
	engine := NewTransactionEngine()
	exec := NewZQLExecutor(engine)
	prog, err := ParseZQL(`BEGIN; UPSERT backlog_item { id: 'BLI-1971-001', title: 'Uncommitted item', description: 'This description is long enough to pass.' };`)
	if err != nil {
		t.Fatalf("ParseZQL: %v", err)
	}
	receipt, err := exec.Execute(context.Background(), prog)
	if err == nil {
		t.Fatalf("expected error for BEGIN without COMMIT, got receipt=%+v", receipt)
	}
	if receipt.Committed {
		t.Fatal("expected Committed=false for unterminated transaction")
	}
	if _, exists := engine.Get(context.Background(), "BLI-1971-001"); exists {
		t.Fatal("uncommitted transaction must not persist object to engine")
	}

	// 2. Nested BEGIN must be rejected.
	progNested, err := ParseZQL(`BEGIN; BEGIN; UPSERT backlog_item { id: 'BLI-1971-002', title: 'Nested item', description: 'This description is long enough to pass.' }; COMMIT;`)
	if err != nil {
		t.Fatalf("ParseZQL nested: %v", err)
	}
	receiptNested, err := exec.Execute(context.Background(), progNested)
	if err == nil || !strings.Contains(err.Error(), "nested BEGIN") {
		t.Fatalf("expected nested BEGIN error, got err=%v receipt=%+v", err, receiptNested)
	}
	if _, exists := engine.Get(context.Background(), "BLI-1971-002"); exists {
		t.Fatal("nested BEGIN transaction must not persist object")
	}
}

func TestZQLExecutor_RejectsMalformedRefsAndEnforcesDryRunParity_Issue1971(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		script string
	}{
		{
			name:   "malformed_goal_refs_traversal_and_int",
			script: `BEGIN; UPSERT requirement { id: 'REQ-1971-001', title: 'Bad refs', description: 'This description is long enough to pass.', goal_refs: ['../../etc/passwd', 5] }; COMMIT;`,
		},
		{
			name:   "malformed_scalar_ref_traversal",
			script: `BEGIN; UPSERT backlog_item { id: 'BLI-1971-003', title: 'Bad scalar ref', description: 'This description is long enough to pass.', priority_plan_ref: '../../etc/passwd' }; COMMIT;`,
		},
		{
			name:   "short_description_rejected_in_dry_run_and_live",
			script: `BEGIN; UPSERT backlog_item { id: 'BLI-1971-004', title: 'Short desc', description: 'x' }; COMMIT;`,
		},
		{
			name:   "oversized_description_rejected_in_dry_run_and_live",
			script: `BEGIN; UPSERT backlog_item { id: 'BLI-1971-005', title: 'Huge desc', description: '` + strings.Repeat("x", maxMutationStringFieldBytes+64) + `' }; COMMIT;`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Dry-run MUST reject.
			dryProg, err := ParseZQL(tc.script)
			if err != nil {
				t.Fatalf("ParseZQL dry-run: %v", err)
			}
			dryProg.ApplyDryRunIsolation()
			dryExec := NewZQLExecutor(NewTransactionEngine())
			if receipt, err := dryExec.Execute(context.Background(), dryProg); err == nil {
				t.Fatalf("expected dry-run rejection for %s, got nil (receipt=%+v)", tc.name, receipt)
			}

			// Live run MUST also reject.
			liveProg, err := ParseZQL(tc.script)
			if err != nil {
				t.Fatalf("ParseZQL live: %v", err)
			}
			liveExec := NewZQLExecutor(NewTransactionEngine())
			if receipt, err := liveExec.Execute(context.Background(), liveProg); err == nil {
				t.Fatalf("expected live rejection for %s, got nil (receipt=%+v)", tc.name, receipt)
			}
		})
	}
}

func TestZQLExecutor_GeneratesCanonicalKindPrefixes_Issue1971(t *testing.T) {
	t.Parallel()

	engine := NewTransactionEngine()
	exec := NewZQLExecutor(engine)
	script := `
		BEGIN;
		LET $g = UPSERT goal { title: 'Canonical Goal', description: 'A valid goal description for prefix test.' };
		LET $p = UPSERT priority_plan { title: 'Canonical Plan', description: 'A valid plan description for prefix test.' };
		LET $b = UPSERT backlog_item { title: 'Canonical BLI', description: 'A valid backlog item description for test.', priority_plan_ref: $p.id };
		COMMIT;
	`
	prog, err := ParseZQL(script)
	if err != nil {
		t.Fatalf("ParseZQL: %v", err)
	}
	receipt, err := exec.Execute(context.Background(), prog)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !receipt.Committed {
		t.Fatal("expected Committed=true")
	}

	checkPrefix := func(varName, wantPrefix string) {
		t.Helper()
		m, ok := receipt.Bindings[varName].(map[string]any)
		if !ok {
			t.Fatalf("missing binding %s", varName)
		}
		id, _ := m["id"].(string)
		if !strings.HasPrefix(id, wantPrefix) {
			t.Fatalf("binding %s generated id %q, want prefix %q", varName, id, wantPrefix)
		}
	}

	checkPrefix("g", "GOAL-")
	checkPrefix("p", "PRI-")
	checkPrefix("b", "BLI-")
}
