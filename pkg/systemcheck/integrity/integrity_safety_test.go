package integrity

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

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestScanDanglingRefs_NilStoreAndCanceledContext(t *testing.T) {
	assert.Nil(t, ScanDanglingRefs(context.Background(), nil, nil, 0))

	store := &mockIntegrityStorage{
		objectsByKind: map[string][]map[string]any{
			objects.KindBacklogItem: {
				{
					objects.FieldKeyID: "BLI-1",
					"goal_ref":         "GOAL-MISSING",
				},
			},
		},
		existingIDs: map[string]bool{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.Empty(t, ScanDanglingRefs(ctx, nil, store, 0))
}

func TestScanDanglingRefs_DeterministicFieldOrderAndNilContext(t *testing.T) {
	store := &mockIntegrityStorage{
		objectsByKind: map[string][]map[string]any{
			objects.KindBacklogItem: {
				{
					objects.FieldKeyID: "BLI-1",
					"z_ref":            "Z-MISSING",
					"a_ref":            "A-MISSING",
					"m_refs":           []string{"M-MISSING"},
				},
			},
		},
		existingIDs: map[string]bool{},
	}

	for i := 0; i < 20; i++ {
		hits := ScanDanglingRefs(nilContext, nil, store, 0)
		require.Len(t, hits, 3)
		assert.Equal(t, "a_ref", hits[0].Field)
		assert.Equal(t, "m_refs", hits[1].Field)
		assert.Equal(t, "z_ref", hits[2].Field)

		limited := ScanDanglingRefs(nilContext, nil, store, 1)
		require.Len(t, limited, 1)
		assert.Equal(t, "a_ref", limited[0].Field)
	}
}

func TestReadObjectComplianceHistoryTail_NonPositiveN(t *testing.T) {
	tmp := t.TempDir()
	histPath := filepath.Join(tmp, "object_compliance.jsonl")
	line := `{"measured_at":"2026-01-01T00:00:00Z","source_path":"a","total_issues":1,"blocking_issues":0,"total_objects":5}` + "\n"
	require.NoError(t, fileutil.WriteFile(histPath, []byte(line), paths.FilePerm600))

	assert.Nil(t, ReadObjectComplianceHistoryTail(histPath, 0))
	assert.Nil(t, ReadObjectComplianceHistoryTail(histPath, -1))
	assert.Nil(t, ReadObjectComplianceHistoryTail(histPath, -100))

	got := ReadObjectComplianceHistoryTail(histPath, 1)
	require.Len(t, got, 1)
	assert.Equal(t, 5, got[0].TotalObjects)
}

func TestBuildKernelIntegrityReport_NilContextAndStoreNoPanic(t *testing.T) {
	tmp := t.TempDir()
	report, err := BuildKernelIntegrityReport(nilContext, tmp, nil, nil)
	require.NoError(t, err)
	assert.True(t, report.DanglingOK)
	assert.Equal(t, 0, report.DanglingRefCount)
}
