package object

import (
	stdctx "context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// dryRunParityCase runs the same update argv with and without --dry-run.
// wantErr is a substring of the shared error; empty means both runs succeed.
type dryRunParityCase struct {
	name    string
	ids     []string
	args    []string
	wantErr string
	field   string
	newVal  string
}

func dryRunParityCases() []dryRunParityCase {
	return []dryRunParityCase{
		{name: "status change refused", ids: []string{"BLI-DRP-STATUS"}, args: []string{"--field", "status=archived"}, wantErr: "manual status updates are restricted"},
		{name: "status in_progress refused", ids: []string{"BLI-DRP-INPROG"}, args: []string{"--field", "status=in_progress"}, wantErr: "BLI-DRP-INPROG"},
		{name: "override without reason refused", ids: []string{"BLI-DRP-NOREASON"}, args: []string{"--field", "status=archived", "--override"}, wantErr: "--reason-code is required"},
		{name: "override short reason refused by break-glass", ids: []string{"BLI-DRP-SHORT"}, args: []string{"--field", "status=archived", "--override", "--reason-code=too short"}, wantErr: "--reason-code must be at least 30 characters"},
		{name: "ref field refused", ids: []string{"BLI-DRP-REF"}, args: []string{"--field", `requirement_refs=["REQ-1"]`}, wantErr: "Direct mutation of reference field"},
		{name: "provenance field refused", ids: []string{"BLI-DRP-PROV"}, args: []string{"--field", "created_at=2020-01-01T00:00:00Z"}, wantErr: "manual mutation of system provenance"},
		{name: "multi-id status refused", ids: []string{"BLI-DRP-MULTI-S1", "BLI-DRP-MULTI-S2"}, args: []string{"--field", "status=archived"}, wantErr: "manual status updates are restricted"},
		{name: "unchanged status allowed", ids: []string{"BLI-DRP-SAME"}, args: []string{"--field", "status=" + objectStatusPlanned, "--field", "description=Same status edit"}, field: objects.FieldKeyDescription, newVal: "Same status edit"},
		{name: "non-status field allowed", ids: []string{"BLI-DRP-TITLE"}, args: []string{"--field", "title=Dry Run Parity Title"}, field: objects.FieldKeyTitle, newVal: "Dry Run Parity Title"},
		{name: "multi-id non-status allowed", ids: []string{"BLI-DRP-MULTI-T1", "BLI-DRP-MULTI-T2"}, args: []string{"--field", "title=Multi Parity Title"}, field: objects.FieldKeyTitle, newVal: "Multi Parity Title"},
	}
}

func TestUpdateDryRun_ManualMutationGuardParity(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	for _, tc := range dryRunParityCases() {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range tc.ids {
				storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(id, "Parity "+id), objectStatusPlanned)
			}
			argv := append(append([]string{"update"}, tc.ids...), tc.args...)
			assertDryRunMatchesCommit(t, tempDir, provider, secCtx, argv, tc)
		})
	}
}

func TestUpdateAllDryRun_ManualMutationGuardParity(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	cases := []dryRunParityCase{
		{name: "status refused", ids: []string{"BLI-DRPA-STATUS"}, args: []string{"--field", "status=archived"}, wantErr: "manual status updates are restricted"},
		{name: "provenance refused", ids: []string{"BLI-DRPA-PROV"}, args: []string{"--field", "created_at=2020-01-01T00:00:00Z"}, wantErr: "manual mutation of system provenance"},
		{name: "non-status allowed", ids: []string{"BLI-DRPA-TITLE"}, args: []string{"--field", "notes=All parity notes"}, field: "notes", newVal: "All parity notes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.ids[0]
			storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(id, "Parity "+id), objectStatusPlanned)
			argv := append([]string{"update", "--all", "--kind", pplanKindBacklogItem, "--filter", "id=" + id}, tc.args...)
			assertDryRunMatchesCommit(t, tempDir, provider, secCtx, argv, tc)
		})
	}
}

// assertDryRunMatchesCommit runs argv with --dry-run, proves nothing was written,
// then runs argv for real and requires the identical outcome.
func assertDryRunMatchesCommit(t *testing.T, root string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, argv []string, tc dryRunParityCase) {
	t.Helper()
	before := snapshotParityObjects(t, provider, secCtx, tc.ids)
	debtBefore := countTechnicalDebt(t, root, provider, secCtx)

	dryArgv := append(append([]string{}, argv...), "--dry-run")
	dryOut, dryErr := executeObjectCommand(t, root, provider, dryArgv...)
	assert.Equal(t, before, snapshotParityObjects(t, provider, secCtx, tc.ids), "dry-run must not write; output: %s", dryOut)
	assert.Equal(t, debtBefore, countTechnicalDebt(t, root, provider, secCtx), "dry-run must not record override debt")

	realOut, realErr := executeObjectCommand(t, root, provider, argv...)
	if tc.wantErr == "" {
		require.NoError(t, dryErr, "dry-run output: %s", dryOut)
		require.NoError(t, realErr, "real output: %s", realOut)
		for _, id := range tc.ids {
			assert.Equal(t, tc.newVal, snapshotParityObjects(t, provider, secCtx, []string{id})[id][tc.field], "real update must apply to %s", id)
		}
		return
	}
	require.Error(t, realErr, "real run must be refused; output: %s", realOut)
	require.Error(t, dryErr, "dry-run must be refused like the real run; output: %s", dryOut)
	assert.Contains(t, realErr.Error(), tc.wantErr)
	assert.Equal(t, realErr.Error(), dryErr.Error(), "dry-run must surface the real run's error and fix hint")
	assert.Equal(t, fmt.Sprintf("%T", realErr), fmt.Sprintf("%T", dryErr))
	assert.Equal(t, before, snapshotParityObjects(t, provider, secCtx, tc.ids), "refused real run must not write")
}

func snapshotParityObjects(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, ids []string) map[string]map[string]any {
	t.Helper()
	snap := make(map[string]map[string]any, len(ids))
	for _, id := range ids {
		obj, err := provider.Read(stdctx.Background(), secCtx, id)
		require.NoError(t, err)
		snap[id] = map[string]any{
			objects.FieldKeyStatus:      objects.GetString(obj, objects.FieldKeyStatus),
			objects.FieldKeyTitle:       objects.GetString(obj, objects.FieldKeyTitle),
			objects.FieldKeyDescription: objects.GetString(obj, objects.FieldKeyDescription),
			objects.FieldKeyCreatedAt:   fmt.Sprint(obj[objects.FieldKeyCreatedAt]),
			"notes":                     objects.GetString(obj, "notes"),
		}
	}
	return snap
}

func countTechnicalDebt(t *testing.T, root string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) int {
	t.Helper()
	return len(technicalDebtIDs(t, root, provider, secCtx))
}

// technicalDebtIDs lists technical_debt on both planes. List now includes
// draft-plane objects, so IDs are de-duplicated.
func technicalDebtIDs(t *testing.T, root string, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext) []string {
	t.Helper()
	seen := map[string]struct{}{}
	var out []string
	add := func(id string) {
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	ids, err := storage.ListObjectDraftPlaneIDs(root, objects.KindTechnicalDebt)
	require.NoError(t, err)
	for _, id := range ids {
		add(id)
	}
	res, err := provider.List(stdctx.Background(), secCtx, pkgctx.GetStorageContext(), storage.ListFilter{Kind: objects.KindTechnicalDebt})
	require.NoError(t, err)
	if res != nil {
		for _, obj := range res.Objects {
			add(objects.GetString(obj, objects.FieldKeyID))
		}
	}
	return out
}
