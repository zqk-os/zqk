package storage

import (
	"testing"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFileObjectStorage_Create_RejectsDanglingRefs(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	ctx := WithCLIOperation(pkgctx.NewSystemContext())

	// 1. Draft create with dangling priority_plan_ref must fail closed.
	err := fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-DANGLING-PRI",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "BLI with dangling plan ref",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyPriorityPlanRef: "PRI-DOES-NOT-EXIST",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid reference")

	// 2. Draft create with dangling requirement_refs must fail closed.
	err = fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-DANGLING-REQ",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "BLI with dangling req ref",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyRequirementRefs: []string{"REQ-DOES-NOT-EXIST"},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid reference")

	// 3. Creating the target first allows the referencing create to succeed.
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "REQ-EXISTS-1",
		objects.FieldKeyKind:          objects.KindRequirement,
		objects.FieldKeyTitle:         "Existing Requirement",
		objects.FieldKeyDescription:   "Existing requirement for ref existence test",
		objects.FieldKeyStatus:        objects.ObjectStatusProposed,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))
	require.NoError(t, fos.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-VALID-REQ",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "BLI with valid req ref",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyRequirementRefs: []string{"REQ-EXISTS-1"},
	}))
}
