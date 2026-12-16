package rollback

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestComputePointDigest_DeterministicAndIgnoresSelfDigest(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 12, 16, 1, 2, 3, 456789000, time.UTC)
	p := &RollbackPoint{
		ID:        "rb-20261216-010203.456789000",
		Timestamp: ts,
		ScopeType: ScopeTypeLifecycle,
		ScopeID:   "priority_plan:PRI-TEST-001:complete",
		ObjectStates: []ObjectState{
			{Kind: "priority_plan", ID: "PRI-TEST-001", State: map[string]any{"status": "in_progress", "id": "PRI-TEST-001"}},
		},
		Metadata: map[string]any{"reason": "pre-transition snapshot"},
	}

	d1, err := ComputePointDigest(p)
	require.NoError(t, err)
	assert.Len(t, d1, 64)

	d2, err := ComputePointDigest(p)
	require.NoError(t, err)
	assert.Equal(t, d1, d2)

	pWithDigest := *p
	pWithDigest.Metadata = map[string]any{
		"reason": "pre-transition snapshot",
		"sha256": d1,
	}
	d3, err := ComputePointDigest(&pWithDigest)
	require.NoError(t, err)
	assert.Equal(t, d1, d3)

	_, err = ComputePointDigest(nil)
	require.Error(t, err)
}

func TestStoreInspect_SuccessAndFailClosed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	store, err := NewStore(dir)
	require.NoError(t, err)

	ts := time.Date(2026, 12, 16, 2, 0, 0, 0, time.UTC)
	p1 := &RollbackPoint{
		ID:        "rb-inspect-001",
		Timestamp: ts,
		ScopeType: ScopeTypeLifecycle,
		ScopeID:   "priority_plan:PRI-001:complete",
		ObjectStates: []ObjectState{
			{Kind: "priority_plan", ID: "PRI-001", State: map[string]any{"id": "PRI-001", "status": "in_progress"}},
			{Kind: "backlog_item", ID: "BLI-001", State: map[string]any{"id": "BLI-001", "status": "in_progress"}},
		},
		Metadata: map[string]any{"reason": "sprint completion gate"},
	}
	require.NoError(t, store.Append(p1))

	report, err := Inspect(dir, "rb-inspect-001")
	require.NoError(t, err)
	assert.Equal(t, "rb-inspect-001", report.ID)
	assert.Equal(t, ScopeTypeLifecycle, report.ScopeType)
	assert.Equal(t, "priority_plan:PRI-001:complete", report.ScopeID)
	assert.Equal(t, "sprint completion gate", report.Reason)
	assert.Equal(t, 2, report.ObjectCount)
	assert.Equal(t, []string{"PRI-001", "BLI-001"}, report.AffectedIDs)
	assert.Len(t, report.Objects, 2)
	assert.Equal(t, "priority_plan", report.Objects[0].Kind)
	assert.Len(t, report.SHA256, 64)

	// Point without explicit reason falls back to scope_type:scope_id
	p2 := &RollbackPoint{
		ID:        "rb-inspect-002",
		Timestamp: ts.Add(time.Minute),
		ScopeType: ScopeTypeMaintenance,
		ScopeID:   "repair:index",
		ObjectStates: []ObjectState{
			{Kind: "backlog_item", ID: "BLI-002", State: map[string]any{"id": "BLI-002"}},
		},
	}
	require.NoError(t, store.Append(p2))
	report2, err := Inspect(dir, "rb-inspect-002")
	require.NoError(t, err)
	assert.Equal(t, "maintenance:repair:index", report2.Reason)

	// Invalid / traversal IDs fail closed
	for _, badID := range []string{"", "   ", "../evil", "foo/bar", `foo\bar`} {
		_, err = Inspect(dir, badID)
		require.Error(t, err, "expected fail-closed error for badID=%q", badID)
	}

	// Unknown ID fails closed
	_, err = Inspect(dir, "rb-does-not-exist")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// Digest mismatch fails closed
	pBadDigest := &RollbackPoint{
		ID:        "rb-bad-digest",
		Timestamp: ts,
		ScopeType: ScopeTypeLifecycle,
		ScopeID:   "backlog_item:BLI-999:complete",
		ObjectStates: []ObjectState{
			{Kind: "backlog_item", ID: "BLI-999", State: map[string]any{"id": "BLI-999"}},
		},
		Metadata: map[string]any{"sha256": "0000000000000000000000000000000000000000000000000000000000000000"},
	}
	require.NoError(t, store.Append(pBadDigest))
	_, err = Inspect(dir, "rb-bad-digest")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sha256 digest mismatch")
}

func TestStoreInspect_UnreadableStoreFailsClosed(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	walDir := filepath.Join(dir, paths.ProjectDataDir, paths.WalDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(walDir, rollbackWALFileName), paths.DirPerm755))

	_, err := Inspect(dir, "rb-any")
	require.Error(t, err)
}
