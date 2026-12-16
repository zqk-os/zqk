package storage

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

type mockSelectiveTransferStorage struct {
	ObjectStorageProvider
	mu   sync.RWMutex
	objs map[string]map[string]any
}

func (m *mockSelectiveTransferStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if obj, ok := m.objs[id]; ok {
		return obj, nil
	}
	return nil, errfmt.Errorf("object %s not found", id)
}

func TestParseConflictPolicy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw     string
		want    ConflictPolicy
		wantErr bool
	}{
		{raw: "", want: ConflictPolicyOverwrite},
		{raw: "overwrite", want: ConflictPolicyOverwrite},
		{raw: "  OVERWRITE ", want: ConflictPolicyOverwrite},
		{raw: "skip", want: ConflictPolicySkip},
		{raw: "Skip", want: ConflictPolicySkip},
		{raw: "error", want: ConflictPolicyError},
		{raw: "ERROR", want: ConflictPolicyError},
		{raw: "merge", wantErr: true},
		{raw: "abort", wantErr: true},
	}

	for _, tc := range cases {
		got, err := ParseConflictPolicy(tc.raw)
		if tc.wantErr {
			require.Error(t, err, "raw=%q", tc.raw)
			continue
		}
		require.NoError(t, err, "raw=%q", tc.raw)
		assert.Equal(t, tc.want, got, "raw=%q", tc.raw)
	}
}

func TestPlanSelectiveImport_ConflictPolicies(t *testing.T) {
	t.Parallel()

	target := &mockSelectiveTransferStorage{
		objs: map[string]map[string]any{
			"POL-EXISTING-1": {"id": "POL-EXISTING-1", "kind": "policy", "title": "Existing Policy"},
			"ASK-EXISTING-1": {"id": "ASK-EXISTING-1", "kind": "agent_skill", "title": "Existing Skill"},
		},
	}

	incoming := []map[string]any{
		{"id": "PER-NEW-2", "kind": "persona", "title": "New Persona 2"},
		{"id": "POL-EXISTING-1", "kind": "policy", "title": "Updated Policy"},
		{"id": "PER-NEW-1", "kind": "persona", "title": "New Persona 1"},
		{"id": "ASK-EXISTING-1", "kind": "agent_skill", "title": "Updated Skill"},
		{"id": "", "kind": "policy"},    // invalid: missing id
		{"id": "NO-KIND-1", "kind": ""}, // invalid: missing kind
		nil,                             // invalid: nil entry
		{"id": "PER-NEW-1", "kind": "persona", "title": "New Persona 1 (last wins)"},
	}

	t.Run("skip preserves existing and creates only missing", func(t *testing.T) {
		t.Parallel()
		plan, err := PlanSelectiveImport(context.Background(), target, incoming, ConflictPolicySkip)
		require.NoError(t, err)
		assert.Equal(t, ConflictPolicySkip, plan.Policy)
		assert.Equal(t, len(incoming), plan.TotalInput)
		assert.Equal(t, 3, plan.InvalidCount)
		assert.Equal(t, []string{"PER-NEW-1", "PER-NEW-2"}, plan.Created)
		assert.Empty(t, plan.Updated)
		assert.Equal(t, []string{"ASK-EXISTING-1", "POL-EXISTING-1"}, plan.Skipped)
		assert.Empty(t, plan.Conflicts)
		assert.False(t, plan.HasConflicts())
		assert.NoError(t, plan.ConflictError())
		require.Len(t, plan.ObjectsToApply, 2)
		assert.Equal(t, "PER-NEW-1", plan.ObjectsToApply[0]["id"])
		assert.Equal(t, "New Persona 1 (last wins)", plan.ObjectsToApply[0]["title"])
		assert.Equal(t, "PER-NEW-2", plan.ObjectsToApply[1]["id"])
	})

	t.Run("overwrite updates existing and creates missing", func(t *testing.T) {
		t.Parallel()
		plan, err := PlanSelectiveImport(context.Background(), target, incoming, ConflictPolicyOverwrite)
		require.NoError(t, err)
		assert.Equal(t, ConflictPolicyOverwrite, plan.Policy)
		assert.Equal(t, []string{"PER-NEW-1", "PER-NEW-2"}, plan.Created)
		assert.Equal(t, []string{"ASK-EXISTING-1", "POL-EXISTING-1"}, plan.Updated)
		assert.Empty(t, plan.Skipped)
		assert.Empty(t, plan.Conflicts)
		assert.NoError(t, plan.ConflictError())
		require.Len(t, plan.ObjectsToApply, 4)
	})

	t.Run("error reports conflicts and produces ConflictError", func(t *testing.T) {
		t.Parallel()
		plan, err := PlanSelectiveImport(context.Background(), target, incoming, ConflictPolicyError)
		require.NoError(t, err)
		assert.Equal(t, ConflictPolicyError, plan.Policy)
		assert.Equal(t, []string{"PER-NEW-1", "PER-NEW-2"}, plan.Created)
		assert.Empty(t, plan.Updated)
		assert.Empty(t, plan.Skipped)
		assert.Equal(t, []string{"ASK-EXISTING-1", "POL-EXISTING-1"}, plan.Conflicts)
		assert.True(t, plan.HasConflicts())
		conflictErr := plan.ConflictError()
		require.Error(t, conflictErr)
		assert.Contains(t, conflictErr.Error(), "ASK-EXISTING-1")
		assert.Contains(t, conflictErr.Error(), "POL-EXISTING-1")
	})
}

func TestPlanSelectiveImport_TargetAwareMissingRefDiagnostics(t *testing.T) {
	t.Parallel()

	target := &mockSelectiveTransferStorage{
		objs: map[string]map[string]any{
			"POL-TARGET-ONLY": {"id": "POL-TARGET-ONLY", "kind": "policy"},
		},
	}

	incoming := []map[string]any{
		{
			"id":          "PER-IMPORT-1",
			"kind":        "persona",
			"skill_refs":  []string{"ASK-IN-SNAPSHOT", "ASK-MISSING-1"},
			"policy_refs": []string{"POL-TARGET-ONLY", "POL-MISSING-SHARED"},
		},
		{
			"id":          "PER-IMPORT-2",
			"kind":        "persona",
			"policy_refs": []string{"POL-MISSING-SHARED"},
		},
		{
			"id":   "ASK-IN-SNAPSHOT",
			"kind": "agent_skill",
		},
	}

	plan, err := PlanSelectiveImport(context.Background(), target, incoming, ConflictPolicySkip)
	require.NoError(t, err)

	// POL-TARGET-ONLY is satisfied by the target kernel and must NOT appear in MissingRefs.
	assert.Equal(t, []string{"POL-TARGET-ONLY"}, plan.ResolvedInTargetRefs)
	assert.Equal(t, []string{"ASK-MISSING-1", "POL-MISSING-SHARED"}, plan.MissingRefs)
	require.Equal(t, []MissingRefDiagnostic{
		{RefID: "ASK-MISSING-1", ReferencedBy: []string{"PER-IMPORT-1"}},
		{RefID: "POL-MISSING-SHARED", ReferencedBy: []string{"PER-IMPORT-1", "PER-IMPORT-2"}},
	}, plan.MissingRefDiagnostics)
}

func TestPlanSelectiveImport_NegativeBoundariesAndConcurrency(t *testing.T) {
	t.Parallel()

	_, err := PlanSelectiveImport(context.Background(), nil, nil, ConflictPolicySkip)
	require.Error(t, err)

	target := &mockSelectiveTransferStorage{
		objs: map[string]map[string]any{
			"POL-1": {"id": "POL-1", "kind": "policy"},
		},
	}

	_, err = PlanSelectiveImport(context.Background(), target, nil, ConflictPolicy("invalid"))
	require.Error(t, err)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = PlanSelectiveImport(cancelledCtx, target, []map[string]any{
		{"id": "POL-2", "kind": "policy"},
	}, ConflictPolicySkip)
	require.Error(t, err)

	// Concurrent calls under -race must be deterministic and race-free.
	incoming := []map[string]any{
		{"id": "POL-1", "kind": "policy"},
		{"id": "POL-2", "kind": "policy", "policy_refs": []string{"POL-1", "POL-MISSING"}},
	}
	var wg sync.WaitGroup
	for range 8 {
		goroutinelabels.NewGoroutine("selective_transfer_race_test", "verify concurrent PlanSelectiveImport safety").
			WithWaitGroup(&wg).
			StartSimple(func() {
				plan, pErr := PlanSelectiveImport(context.Background(), target, incoming, ConflictPolicySkip)
				assert.NoError(t, pErr)
				assert.Equal(t, []string{"POL-2"}, plan.Created)
				assert.Equal(t, []string{"POL-1"}, plan.Skipped)
				assert.Equal(t, []string{"POL-MISSING"}, plan.MissingRefs)
			})
	}
	wg.Wait()
}
