package validation

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateCriteriaBoundTestCasesPassing_BlocksOnFailingStatusAndHealth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gv := NewGoValidator()

	// 1. Failing test_case status (error) via forward test_case_refs blocks promotion to validated.
	critForward := map[string]any{
		objects.FieldKeyID:           "CRIT-FAIL-STATUS",
		objects.FieldKeyKind:         objects.KindCriteria,
		objects.FieldKeyStatus:       objects.ObjectStatusValidated,
		objects.FieldKeyTestCaseRefs: []string{"TST-ERR-1"},
	}
	optsErrStatus := &ValidationOptions{
		CurrentState: objects.ObjectStatusInProgress,
		ObjectStatusLookup: func(id string) (string, error) {
			if id == "TST-ERR-1" {
				return objects.ObjectStatusError, nil
			}
			return objects.ObjectStatusActive, nil
		},
	}
	errs, _ := gv.validateLifecycleState(ctx, objects.KindCriteria, objects.ObjectStatusValidated, objects.ObjectStatusInProgress, critForward, optsErrStatus)
	require.NotEmpty(t, errs)
	assert.Equal(t, ruleCriteriaBoundTestCaseFailing, errs[0].Rule)

	// 2. Failing latest health.jsonl outcome via reverse DependentsLookup blocks promotion to validated.
	root := t.TempDir()
	healthPath := filepath.Join(
		root,
		paths.ProjectDataDir,
		paths.LogsDir,
		paths.SchedulerJobLogsSubdir,
		paths.SchedulerCVSSubdir,
		paths.SchedulerTestBundlesSubdir,
		"health.jsonl",
	)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(healthPath)))
	require.NoError(t, fileutil.WriteFile(healthPath, []byte(
		`{"test_case_id":"TST-HEALTH-1","test_outcome":"pass"}`+"\n"+
			`{"test_case_id":"TST-HEALTH-1","test_outcome":"test_fail"}`+"\n",
	), paths.FilePerm644))

	critReverse := map[string]any{
		objects.FieldKeyID:     "CRIT-FAIL-HEALTH",
		objects.FieldKeyKind:   objects.KindCriteria,
		objects.FieldKeyStatus: objects.ObjectStatusValidated,
	}
	optsHealthFail := &ValidationOptions{
		CurrentState: objects.ObjectStatusInProgress,
		ProjectRoot:  root,
		DependentsLookup: func(id string) []string {
			if id == "CRIT-FAIL-HEALTH" {
				return []string{"TST-HEALTH-1"}
			}
			return nil
		},
		ObjectStatusLookup: func(id string) (string, error) {
			return objects.ObjectStatusActive, nil
		},
	}
	errs, _ = gv.validateLifecycleState(ctx, objects.KindCriteria, objects.ObjectStatusValidated, objects.ObjectStatusInProgress, critReverse, optsHealthFail)
	require.NotEmpty(t, errs)
	assert.Equal(t, ruleCriteriaBoundTestCaseFailing, errs[0].Rule)

	// 3. Subsequent passing run in health.jsonl unblocks promotion to validated.
	require.NoError(t, fileutil.WriteFile(healthPath, []byte(
		`{"test_case_id":"TST-HEALTH-1","test_outcome":"test_fail"}`+"\n"+
			`{"test_case_id":"TST-HEALTH-1","test_outcome":"pass"}`+"\n",
	), paths.FilePerm644))

	errs, _ = gv.validateLifecycleState(ctx, objects.KindCriteria, objects.ObjectStatusValidated, objects.ObjectStatusInProgress, critReverse, optsHealthFail)
	assert.Empty(t, errs)
}
