package system

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStateCommitKinds_IncludesRequiredProjectKindsAndReportsEphemeralSkips_GH2734(t *testing.T) {
	t.Parallel()

	kinds := stateCommitKinds()
	kindSet := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		kindSet[k] = true
	}

	for _, required := range []string{
		objects.KindSchedulerJob,
		"team_configuration",
		objects.KindTechnicalSpec,
		objects.KindObjectSpec,
		objects.KindAgentTask,
	} {
		assert.True(t, kindSet[required], "stateCommitKinds() must include %q", required)
	}

	// Verify stateCommitKindsForProject reports live ephemeral dirs as skipped.
	tmpDir := t.TempDir()
	auditDir := filepath.Join(tmpDir, paths.ProcessDir, "audit")
	require.NoError(t, fileutil.MkdirAll(auditDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(auditDir, "AUD-1.yaml"), []byte("id: AUD-1\nkind: audit_event\n"), paths.FilePerm644))

	_, skipped := stateCommitKindsForProject(tmpDir)
	assert.Contains(t, skipped, objects.KindAuditEvent)
}

func TestCompareAllFields_SemanticEqualityForSlicesMapsNumbersAndTimestamps_GH2734(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 4, 1, 12, 34, 56, 789000000, time.UTC)

	expanded := map[string]any{
		"id":            "BLI-1",
		"kind":          "backlog_item",
		"criteria_refs": []any{"CRIT-1", "CRIT-2"},
		"req_refs":      []any{"REQ-1"},
		"priority":      float64(1),
		"labels":        map[string]any{"env": "prod", "tier": "1"},
		"completed_at":  ts.Truncate(time.Second).Format(time.RFC3339),
		"version":       "v0.11.49",
	}
	live := map[string]any{
		"id":            "BLI-1",
		"kind":          "backlog_item",
		"criteria_refs": []string{"CRIT-1", "CRIT-2"},
		"req_refs":      []string{"REQ-1"},
		"priority":      int(1),
		"labels":        map[string]string{"env": "prod", "tier": "1"},
		"completed_at":  ts.Format(time.RFC3339Nano),
		"version":       "v0.11.49",
	}

	match, diffs := compareObjects(expanded, live, nil)
	assert.True(t, match, "expected semantically equal objects to match, got diffs: %v", diffs)
	assert.Empty(t, diffs)

	// Genuine difference must still be detected.
	live["criteria_refs"] = []string{"CRIT-1", "CRIT-999"}
	match2, diffs2 := compareObjects(expanded, live, nil)
	assert.False(t, match2)
	assert.Contains(t, diffs2, "criteria_refs")
}

func TestStateDiff_IncludesFieldNameInModifiedOutput_GH2734(t *testing.T) {
	tmpDir := setupDiffTest(t)

	objsA := []map[string]any{
		{"id": "REQ-201", "kind": "requirement", "title": "Req B", "status": "draft", "criteria_refs": []any{"CRIT-1"}},
	}
	objsB := []map[string]any{
		{"id": "REQ-201", "kind": "requirement", "title": "Req B", "status": "complete", "criteria_refs": []string{"CRIT-1"}},
	}

	snapA := writeTestCSnap(t, tmpDir, "snap_a.csnap", objsA)
	snapB := writeTestCSnap(t, tmpDir, "snap_b.csnap", objsB)

	output, err := executeDiffCmd(tmpDir, snapA, snapB)
	require.NoError(t, err)

	assert.Contains(t, output, "status: expanded=draft, live=complete")
	assert.NotContains(t, output, "criteria_refs")
}

type mockRefStorage struct {
	storage.ObjectStorageProvider
	objs map[string]map[string]any
}

func (m *mockRefStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := m.objs[id]; ok {
		return obj, nil
	}
	return nil, assert.AnError
}

func TestSnapshotScenario_IncludeRefsClosureAndMissingRefWarning_GH2734(t *testing.T) {
	t.Parallel()

	store := &mockRefStorage{
		objs: map[string]map[string]any{
			"PER-1": {
				"id":          "PER-1",
				"kind":        "persona",
				"skill_refs":  []string{"ASK-1"},
				"policy_refs": []string{"POL-1", "POL-MISSING"},
			},
			"ASK-1": {
				"id":          "ASK-1",
				"kind":        "agent_skill",
				"policy_refs": []string{"POL-2"},
			},
			"POL-1": {"id": "POL-1", "kind": "policy"},
			"POL-2": {"id": "POL-2", "kind": "policy"},
		},
	}

	// Without --include-refs: seed only, reports missing refs.
	ids, missing := expandObjectIDsWithReferences(context.Background(), store, []string{"PER-1"}, false)
	assert.Equal(t, []string{"PER-1"}, ids)
	assert.Equal(t, []string{"ASK-1", "POL-1", "POL-MISSING"}, missing)

	// With --include-refs: transitive closure PER-1 -> ASK-1, POL-1 -> POL-2; reports dangling POL-MISSING.
	closureIDs, closureMissing := expandObjectIDsWithReferences(context.Background(), store, []string{"PER-1"}, true)
	assert.ElementsMatch(t, []string{"PER-1", "ASK-1", "POL-1", "POL-2"}, closureIDs)
	assert.Equal(t, []string{"POL-MISSING"}, closureMissing)
}

func TestFindUnresolvedRestoredReferences_GH2734(t *testing.T) {
	t.Parallel()

	store := &mockRefStorage{
		objs: map[string]map[string]any{
			"POL-EXISTING-1": {"id": "POL-EXISTING-1", "kind": "policy"},
		},
	}

	expanded := []map[string]any{
		{
			"id":          "PER-PARTIAL-1",
			"kind":        "persona",
			"title":       "Partial Persona",
			"skill_refs":  []string{"ASK-IN-SNAPSHOT", "ASK-MISSING-1"},
			"policy_refs": []string{"POL-EXISTING-1", "POL-MISSING-1"},
		},
		{
			"id":   "ASK-IN-SNAPSHOT",
			"kind": "agent_skill",
		},
	}

	unresolved := findUnresolvedRestoredReferences(context.Background(), store, expanded)
	assert.Equal(t, []string{"ASK-MISSING-1", "POL-MISSING-1"}, unresolved)
}
