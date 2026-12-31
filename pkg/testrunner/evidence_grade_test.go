package testrunner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestRunTestCase_EvidenceGradeMinimumGate(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	_, err := objects.RefreshMaterializedSpecIndex(proj.Root)
	require.NoError(t, err)
	sp := proj.FileStorage
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	critReplayed := "CRIT-EXEC-ONLY-1"
	critExecuted := "CRIT-EXEC-ONLY-2"
	tcReplayed := "TST-REPLAYED-1"
	tcExecuted := "TST-EXECUTED-1"

	for _, cid := range []string{critReplayed, critExecuted} {
		require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:               cid,
			objects.FieldKeyKind:             objects.KindCriteria,
			objects.FieldKeyTitle:            "Criterion requiring executed evidence",
			objects.FieldKeyDescription:      "Criterion requiring executed evidence description",
			objects.FieldKeyCategory:         "test",
			objects.FieldKeyStatus:           objects.ObjectStatusAwaitingVerification,
			objects.FieldKeyMinEvidenceGrade: string(objects.EvidenceGradeExecuted),
		}))
	}

	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            tcReplayed,
		objects.FieldKeyKind:          objects.KindTestCase,
		objects.FieldKeyTitle:         "Replayed test case",
		objects.FieldKeyDescription:   "Replayed test case description",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyEvidenceGrade: string(objects.EvidenceGradeReplayed),
		objects.FieldKeyCriteriaRefs:  []string{critReplayed},
		objects.FieldKeyVerificationSuites: []string{
			critReplayed + ": echo ok",
		},
	}))

	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            tcExecuted,
		objects.FieldKeyKind:          objects.KindTestCase,
		objects.FieldKeyTitle:         "Executed test case",
		objects.FieldKeyDescription:   "Executed test case description",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyEvidenceGrade: string(objects.EvidenceGradeExecuted),
		objects.FieldKeyCriteriaRefs:  []string{critExecuted},
		objects.FieldKeyVerificationSuites: []string{
			critExecuted + ": echo ok",
		},
	}))

	// Replayed test case must NOT complete a criterion requiring executed.
	resReplayed, err := RunTestCase(ctx, sp, proj.Root, tcReplayed, RunOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(objects.EvidenceGradeReplayed), resReplayed.EvidenceGrade)
	assert.Equal(t, 0, resReplayed.PassedCriteria)
	assert.Equal(t, 1, resReplayed.FailedCriteria)
	assert.False(t, resReplayed.TestCaseCompleted)
	require.Len(t, resReplayed.CriteriaResults, 1)
	assert.False(t, resReplayed.CriteriaResults[0].Passed)
	assert.Contains(t, resReplayed.CriteriaResults[0].Error, "does not meet minimum required grade")

	critAfterFail, err := sp.Read(ctx, secCtx, critReplayed)
	require.NoError(t, err)
	assert.NotEqual(t, objects.ObjectStatusComplete, critAfterFail[objects.FieldKeyStatus])

	// Executed test case MUST complete the criterion and record evidence_grade.
	resExecuted, err := RunTestCase(ctx, sp, proj.Root, tcExecuted, RunOptions{})
	require.NoError(t, err)
	require.Len(t, resExecuted.CriteriaResults, 1)
	require.Empty(t, resExecuted.CriteriaResults[0].Error)
	require.True(t, resExecuted.CriteriaResults[0].Passed)
	assert.Equal(t, string(objects.EvidenceGradeExecuted), resExecuted.EvidenceGrade)
	assert.Equal(t, 1, resExecuted.PassedCriteria)
	assert.Equal(t, 0, resExecuted.FailedCriteria)
	assert.True(t, resExecuted.TestCaseCompleted)

	critAfterPass, err := sp.Read(ctx, secCtx, critExecuted)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusComplete, critAfterPass[objects.FieldKeyStatus])
	assert.Equal(t, string(objects.EvidenceGradeExecuted), critAfterPass[objects.FieldKeyEvidenceGrade])
}
