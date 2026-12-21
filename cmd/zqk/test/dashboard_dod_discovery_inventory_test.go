package test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testdiscovery"
)

func brokenLineage() *LineageChain {
	return &LineageChain{
		IsIntact:     false,
		BrokenReason: "missing root object and requirement/backlog item bindings",
	}
}

func intactLineage() *LineageChain {
	return &LineageChain{
		RootObject:   &LineageNode{ID: "GOAL-1", Kind: objects.KindGoal, Status: objects.ObjectStatusActive},
		Requirements: []*LineageNode{{ID: "REQ-1", Kind: objects.KindRequirement, Status: objects.ObjectStatusActive}},
		IsIntact:     true,
	}
}

func TestDashboardState_ValidateTPMDefinitionOfDone_GeneratedDiscoveryInventory(t *testing.T) {
	state := NewDashboardState()
	state.TestCases["TST-INTACT-1"] = &TestCaseModel{
		ID:      "TST-INTACT-1",
		Title:   "Intact Active Suite",
		Status:  objects.ObjectStatusActive,
		Lineage: intactLineage(),
	}
	state.TestCases["TST-GO-002e03a6"] = &TestCaseModel{
		ID:          "TST-GO-002e03a6",
		Title:       "[GO] TestFlagCollisions (cmd/zqk/app/flag_collision_test.go)",
		Description: "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
		Status:      objects.ObjectStatusOriginated,
		Category:    "unit",
		Lineage:     brokenLineage(),
	}
	state.TestCaseOrder = []string{"TST-INTACT-1", "TST-GO-002e03a6"}

	var outBuf, errBuf bytes.Buffer
	err := state.ValidateTPMDefinitionOfDone(&outBuf, &errBuf)
	require.NoError(t, err, "generated discovery inventory without authored lineage must not fail DoD; stderr=%s", errBuf.String())
	assert.Contains(t, outBuf.String(), "TPM Definition of Done SATISFIED")
	assert.Contains(t, outBuf.String(), "All 1 test case chains")
	assert.Contains(t, outBuf.String(), "1 generated discovery inventory without authored lineage")
}

func TestDashboardState_ValidateTPMDefinitionOfDone_AuthoredOriginatedStillFailsClosed(t *testing.T) {
	cases := map[string]*TestCaseModel{
		"authored originated": {
			ID:          "TST-1797744934289706001-482f402e",
			Title:       "Authored originated test case",
			Description: "Authored test case with incomplete lineage.",
			Status:      objects.ObjectStatusOriginated,
			Category:    "unit",
			Lineage:     brokenLineage(),
		},
		"generated id without discovery description": {
			ID:          "TST-GO-00abcdef",
			Title:       "Authored test whose identifier resembles discovery",
			Description: "Authored unit test.",
			Status:      objects.ObjectStatusOriginated,
			Category:    "unit",
			Lineage:     brokenLineage(),
		},
		"discovery description without generated id": {
			ID:          "TST-AUTHORED-DISCOVERY-NOTE",
			Title:       "Authored test mentioning discovery",
			Description: "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
			Status:      objects.ObjectStatusOriginated,
			Lineage:     brokenLineage(),
		},
		"language mismatch between id and description": {
			ID:          "TST-PYTHON-00abcdef",
			Title:       "Mismatched discovery language",
			Description: "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
			Status:      objects.ObjectStatusOriginated,
			Lineage:     brokenLineage(),
		},
		"discovered inventory with broken requirement binding": {
			ID:              "TST-GO-00abcdef",
			Title:           "[GO] Bound discovered test",
			Description:     "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
			Status:          objects.ObjectStatusOriginated,
			Category:        "unit",
			RequirementRefs: []string{"REQ-MISSING"},
			Lineage:         brokenLineage(),
		},
		"discovered inventory with criterion binding": {
			ID:          "TST-GO-00abcdef",
			Title:       "[GO] Discovered test linked to criterion",
			Description: "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
			Status:      objects.ObjectStatusOriginated,
			Category:    "unit",
			Criteria:    []*CriterionState{{ID: "CRIT-UNBOUND", Status: objects.ObjectStatusOriginated}},
			Lineage:     brokenLineage(),
		},
	}

	for name, broken := range cases {
		t.Run(name, func(t *testing.T) {
			state := NewDashboardState()
			state.TestCases["TST-INTACT-1"] = &TestCaseModel{
				ID:      "TST-INTACT-1",
				Title:   "Intact Active Suite",
				Status:  objects.ObjectStatusActive,
				Lineage: intactLineage(),
			}
			state.TestCases[broken.ID] = broken
			state.TestCaseOrder = []string{"TST-INTACT-1", broken.ID}

			var outBuf, errBuf bytes.Buffer
			err := state.ValidateTPMDefinitionOfDone(&outBuf, &errBuf)
			require.Error(t, err, "broken authored lineage must fail the Definition of Done")
			assert.Contains(t, errBuf.String(), "TPM Definition of Done FAILED")
			assert.Contains(t, errBuf.String(), "1 of 2 test case chain(s)")
			assert.Contains(t, errBuf.String(), broken.ID)
			assert.Contains(t, errBuf.String(), "[originated]")
		})
	}
}

func TestDashboardState_ValidateTPMDefinitionOfDone_ArchivedAndDeprecatedDiscoveryUnchanged(t *testing.T) {
	state := NewDashboardState()
	state.TestCases["TST-INTACT-1"] = &TestCaseModel{
		ID:      "TST-INTACT-1",
		Title:   "Intact Active Suite",
		Status:  objects.ObjectStatusActive,
		Lineage: intactLineage(),
	}
	for id, status := range map[string]string{
		"TST-GO-00000001": objects.ObjectStatusArchived,
		"TST-GO-00000002": objects.ObjectStatusDeprecated,
	} {
		state.TestCases[id] = &TestCaseModel{
			ID:          id,
			Title:       "[GO] Retired discovered test",
			Description: "Discovered automated test in go at cmd/zqk/app/flag_collision_test.go:19",
			Status:      status,
			Category:    "unit",
			Lineage:     brokenLineage(),
		}
	}
	state.TestCases["TST-ARCHIVED-AUTHORED"] = &TestCaseModel{
		ID:      "TST-ARCHIVED-AUTHORED",
		Title:   "Archived authored test",
		Status:  objects.ObjectStatusArchived,
		Lineage: brokenLineage(),
	}
	state.TestCaseOrder = []string{"TST-INTACT-1", "TST-GO-00000001", "TST-GO-00000002", "TST-ARCHIVED-AUTHORED"}

	var outBuf, errBuf bytes.Buffer
	err := state.ValidateTPMDefinitionOfDone(&outBuf, &errBuf)
	require.NoError(t, err)
	out := outBuf.String()
	assert.Contains(t, out, "All 1 test case chains")
	assert.Contains(t, out, "3 exempt: archived/deprecated")
	assert.NotContains(t, out, "generated discovery inventory")
}

func TestDashboardCheckDoD_GeneratedDiscoveryInventoryFromStorage(t *testing.T) {
	_, sp := setupCycle140TestProject(t)

	stdctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-STARTER-DISCOVERY",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyTitle:         "Starter Goal",
		objects.FieldKeyDescription:   "Starter goal anchoring intact traceability lineage.",
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "REQ-STARTER-DISCOVERY",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyTitle:         "Starter Requirement",
		objects.FieldKeyDescription:   "Starter requirement linked to the starter goal.",
		objects.FieldKeyGoalRefs:      []string{"GOAL-STARTER-DISCOVERY"},
	}))
	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:              "TST-STARTER-DISCOVERY",
		objects.FieldKeyKind:            objects.KindTestCase,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:          objects.ObjectStatusActive,
		objects.FieldKeyTitle:           "Starter Intact Test Case",
		objects.FieldKeyDescription:     "Starter test case with intact lineage to REQ and GOAL.",
		objects.FieldKeyRequirementRefs: []string{"REQ-STARTER-DISCOVERY"},
	}))

	engine := testdiscovery.NewEngine()
	discovered, err := engine.GenerateTestCaseObject(testdiscovery.DiscoveredTarget{
		Language: "go",
		Path:     "cmd/zqk/app/flag_collision_test.go",
		Line:     19,
		Function: "TestFlagCollisions",
	}, "")
	require.NoError(t, err)
	discoveredID, _ := discovered[objects.FieldKeyID].(string)
	require.Regexp(t, `^TST-GO-[0-9a-f]{8}$`, discoveredID)
	require.NoError(t, sp.Create(stdctx, secCtx, discovered))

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

	dodOut, dodErrOut, dodErr := runDash("--check-dod")
	require.NoError(t, dodErr, "generated discovery inventory must not fail DoD; stderr=%s", dodErrOut)
	assert.Contains(t, dodOut, "TPM Definition of Done SATISFIED")
	assert.Contains(t, dodOut, "1 generated discovery inventory without authored lineage")

	require.NoError(t, sp.Create(stdctx, secCtx, map[string]any{
		objects.FieldKeyID:            "TST-UNBOUND-AUTHORED-DISCOVERY",
		objects.FieldKeyKind:          objects.KindTestCase,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusOriginated,
		objects.FieldKeyCategory:      "unit",
		objects.FieldKeyTitle:         "Authored originated test case",
		objects.FieldKeyDescription:   "Authored test case with no requirement or backlog item binding.",
	}))

	_, dodErrOut, dodErr = runDash("--check-dod")
	require.Error(t, dodErr, "authored originated test case with broken lineage must fail closed")
	assert.Contains(t, dodErrOut, "TPM Definition of Done FAILED")
	assert.Contains(t, dodErrOut, "TST-UNBOUND-AUTHORED-DISCOVERY")
	assert.NotContains(t, dodErrOut, discoveredID)
}
