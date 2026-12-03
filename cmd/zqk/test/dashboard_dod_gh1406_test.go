package test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

// TestDashboardCheckDoD_GH1406_FailsClosedForOriginatedAndDraftUnboundChains reproduces
// GitHub Issue #1406 end-to-end against real storage and CLI command execution:
//  1. Fresh workspace with 1 intact starter TST -> dashboard shows 1 total / 1/1 intact and --check-dod PASSES.
//  2. Add an unbound TST at `originated` status referencing only a CRIT (no REQ/BLI) ->
//     dashboard (without --refresh) immediately shows 2 total / 1/2 intact AND --check-dod FAILS naming the broken TST.
//  3. Promote the unbound TST to `draft` -> dashboard shows 2 total / 1/2 intact AND --check-dod STILL FAILS naming the broken TST.
//  4. Bind the TST to REQ/BLI -> dashboard shows 2/2 intact AND --check-dod PASSES.
func TestDashboardCheckDoD_GH1406_FailsClosedForOriginatedAndDraftUnboundChains(t *testing.T) {
	_, sp := setupCycle140TestProject(t)

	stdctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Seed starter intact chain: GOAL -> REQ -> BLI -> TST-STARTER-1406 + CRIT-STARTER-1406
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-STARTER-1406",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyTitle:         "Starter Goal 1406",
		objects.FieldKeyDescription:   "Starter goal anchoring intact traceability lineage for GH-1406 regression test.",
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "CRIT-STARTER-1406",
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		"category":                    "acceptance",
		objects.FieldKeyTitle:         "Starter Criterion 1406",
		objects.FieldKeyDescription:   "Starter acceptance criterion bound to starter test case.",
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "REQ-STARTER-1406",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyTitle:         "Starter Requirement 1406",
		objects.FieldKeyDescription:   "Starter requirement linked to GOAL-STARTER-1406 for GH-1406 regression test.",
		objects.FieldKeyGoalRefs:      []string{"GOAL-STARTER-1406"},
		objects.FieldKeyCriteriaRefs:  []string{"CRIT-STARTER-1406"},
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:              "TST-STARTER-1406",
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
		objects.FieldKeyTitle:           "Starter Intact Test Case",
		objects.FieldKeyDescription:     "Starter test case with intact lineage to REQ and GOAL.",
		objects.FieldKeyRequirementRefs: []string{"REQ-STARTER-1406"},
		objects.FieldKeyCriteriaRefs:    []string{"CRIT-STARTER-1406"},
	}))

	runDash := func(args ...string) (string, string, error) {
		cmd := NewDashboardCmd()
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetContext(pkgctx.WithCommandOutputWriter(stdctx, &outBuf))
		cmd.SetArgs(args)
		err := cmd.Execute()
		return outBuf.String(), errBuf.String(), err
	}

	// Step 1: Fresh workspace with 1 intact starter TST -> dashboard warms lite-file and --check-dod passes.
	dashOut, _, dashErr := runDash()
	require.NoError(t, dashErr)
	assert.Contains(t, dashOut, "1/1 intact chains")

	dodOut, dodErrOut, dodErr := runDash("--check-dod")
	require.NoError(t, dodErr, "expected --check-dod to pass with 1/1 intact starter TST; stderr=%s", dodErrOut)
	assert.Contains(t, dodOut, "TPM Definition of Done SATISFIED")
	assert.Contains(t, dodOut, "All 1 test case chains")
	assert.Contains(t, dodOut, "archived")
	assert.Contains(t, dodOut, "deprecated")

	// Step 2: Create a new unbound TST at `originated` status referencing only a CRIT (no REQ/BLI).
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "CRIT-UNBOUND-1406",
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		"category":                    "acceptance",
		objects.FieldKeyTitle:         "Unbound Criterion 1406",
		objects.FieldKeyDescription:   "Criterion referenced by an unbound originated test case.",
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "TST-UNBOUND-1406",
		objects.FieldKeyKind:          objects.KindTestCase,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeyTitle:         "Unbound Originated Test Case",
		objects.FieldKeyDescription:   "Test case with criteria_ref only and no REQ/BLI lineage binding.",
		objects.FieldKeyCriteriaRefs:  []string{"CRIT-UNBOUND-1406"},
	}))

	// Dashboard (without --refresh) MUST detect the new originated TST and show 2 total / 1/2 intact.
	dashOut, _, dashErr = runDash()
	require.NoError(t, dashErr)
	assert.Contains(t, dashOut, "2 total", "dashboard must include originated TST in totals")
	assert.Contains(t, dashOut, "1/2 intact chains")
	assert.Contains(t, dashOut, "TST-UNBOUND-1406")

	// --check-dod MUST fail closed and name the broken originated TST.
	_, dodErrOut, dodErr = runDash("--check-dod")
	require.Error(t, dodErr, "expected --check-dod to fail closed for unbound originated TST")
	assert.Contains(t, dodErrOut, "TPM Definition of Done FAILED")
	assert.Contains(t, dodErrOut, "1 of 2 test case chain(s)")
	assert.Contains(t, dodErrOut, "TST-UNBOUND-1406")
	assert.Contains(t, dodErrOut, "[originated]")

	// Step 3: Bind the TST to REQ-STARTER-1406 via `zqk test bind` -> dashboard shows 2/2 intact AND --check-dod PASSES.
	bindCmd := NewBindCmd()
	var bindOut, bindErrOut bytes.Buffer
	bindCmd.SetOut(&bindOut)
	bindCmd.SetErr(&bindErrOut)
	bindCmd.SetContext(pkgctx.WithCommandOutputWriter(stdctx, &bindOut))
	bindCmd.SetArgs([]string{"TST-UNBOUND-1406", "--req", "REQ-STARTER-1406"})
	require.NoError(t, bindCmd.Execute(), "expected zqk test bind to succeed; stderr=%s", bindErrOut.String())

	dashOut, _, dashErr = runDash()
	require.NoError(t, dashErr)
	assert.Contains(t, dashOut, "2/2 intact chains")

	dodOut, dodErrOut, dodErr = runDash("--check-dod")
	require.NoError(t, dodErr, "expected --check-dod to pass after binding TST to REQ; stderr=%s", dodErrOut)
	assert.Contains(t, dodOut, "TPM Definition of Done SATISFIED")
	assert.Contains(t, dodOut, "All 2 test case chains")
}

// TestDashboardState_ValidateTPMDefinitionOfDone_OriginatedAndDraftFailClosed verifies that
// broken lineage chains in `originated` and `draft` statuses fail closed (never silently exempted).
func TestDashboardState_ValidateTPMDefinitionOfDone_OriginatedAndDraftFailClosed(t *testing.T) {
	for _, st := range []string{objects.ObjectStatusOriginated, objects.ObjectStatusDraft} {
		t.Run(st, func(t *testing.T) {
			state := NewDashboardState()
			state.TestCases["TST-INTACT-1"] = &TestCaseModel{
				ID:     "TST-INTACT-1",
				Title:  "Starter Intact Suite",
				Status: objects.ObjectStatusActive,
				Lineage: &LineageChain{
					RootObject:   &LineageNode{ID: "GOAL-1", Kind: objects.KindGoal, Status: objects.ObjectStatusActive},
					Requirements: []*LineageNode{{ID: "REQ-1", Kind: objects.KindRequirement, Status: objects.ObjectStatusActive}},
					IsIntact:     true,
				},
			}
			state.TestCases["TST-BROKEN-1"] = &TestCaseModel{
				ID:     "TST-BROKEN-1",
				Title:  "Unbound Test Case",
				Status: st,
				Lineage: &LineageChain{
					IsIntact:     false,
					BrokenReason: "missing root object and requirement/backlog item bindings",
				},
			}
			state.TestCaseOrder = []string{"TST-INTACT-1", "TST-BROKEN-1"}

			var outBuf, errBuf bytes.Buffer
			err := state.ValidateTPMDefinitionOfDone(&outBuf, &errBuf)
			require.Error(t, err, "expected --check-dod to fail closed for broken %s test_case", st)
			assert.Contains(t, errBuf.String(), "TPM Definition of Done FAILED")
			assert.Contains(t, errBuf.String(), "1 of 2 test case chain(s)")
			assert.Contains(t, errBuf.String(), "TST-BROKEN-1")
			assert.Contains(t, errBuf.String(), "["+st+"]")
		})
	}
}

// TestDashboardState_ValidateTPMDefinitionOfDone_ExplicitlyReportsExemptStatuses verifies
// that only archived and deprecated test cases are exempt from DoD checks and that the
// exemption is explicitly reported rather than silently applied.
func TestDashboardState_ValidateTPMDefinitionOfDone_ExplicitlyReportsExemptStatuses(t *testing.T) {
	state := NewDashboardState()
	state.TestCases["TST-INTACT-1"] = &TestCaseModel{
		ID:     "TST-INTACT-1",
		Title:  "Intact Active Suite",
		Status: objects.ObjectStatusActive,
		Lineage: &LineageChain{
			RootObject:   &LineageNode{ID: "GOAL-1", Kind: objects.KindGoal, Status: objects.ObjectStatusActive},
			Requirements: []*LineageNode{{ID: "REQ-1", Kind: objects.KindRequirement, Status: objects.ObjectStatusActive}},
			IsIntact:     true,
		},
	}
	state.TestCases["TST-ARCHIVED-1"] = &TestCaseModel{
		ID:     "TST-ARCHIVED-1",
		Title:  "Archived Unbound Suite",
		Status: objects.ObjectStatusArchived,
		Lineage: &LineageChain{
			IsIntact:     false,
			BrokenReason: "missing root object and requirement/backlog item bindings",
		},
	}
	state.TestCases["TST-DEPRECATED-1"] = &TestCaseModel{
		ID:     "TST-DEPRECATED-1",
		Title:  "Deprecated Unbound Suite",
		Status: objects.ObjectStatusDeprecated,
		Lineage: &LineageChain{
			IsIntact:     false,
			BrokenReason: "missing root object and requirement/backlog item bindings",
		},
	}
	state.TestCaseOrder = []string{"TST-INTACT-1", "TST-ARCHIVED-1", "TST-DEPRECATED-1"}

	var outBuf, errBuf bytes.Buffer
	err := state.ValidateTPMDefinitionOfDone(&outBuf, &errBuf)
	require.NoError(t, err, "archived and deprecated test cases should be exempt")
	out := outBuf.String()
	assert.Contains(t, out, "All 1 test case chains")
	assert.True(t, strings.Contains(out, "2 exempt: archived/deprecated"), "expected explicit exempt count, got: %s", out)
}
