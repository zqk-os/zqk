package tpm

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestStrategicReadinessView_NilGuards(t *testing.T) {
	var nilView *StrategicReadinessView
	assert.Nil(t, nilView.BuildPayload())
	assert.Nil(t, nilView.GetSnapshot())
	ok, cands := nilView.CheckRunwayReplenishment()
	assert.False(t, ok)
	assert.Nil(t, cands)
	loaded, err := nilView.LoadFromLiteFile()
	assert.False(t, loaded)
	assert.Error(t, err)
	assert.Error(t, nilView.SaveToLiteFile())
	assert.Error(t, nilView.ScanFromStorageWithSecurity(context.Background(), nil, nil))
	assert.NotPanics(t, func() {
		nilView.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition})
	})

	view := NewStrategicReadinessView(t.TempDir())
	assert.Error(t, view.ScanFromStorageWithSecurity(context.Background(), nil, nil))
}

func TestStrategicReadinessView_DeepCloneAndDeterministicOrder(t *testing.T) {
	view := NewStrategicReadinessView(t.TempDir())
	view.engine = nil // exercise direct atomic save path as well
	view.mu.Lock()
	view.requirements["REQ-Z"] = &RequirementReadinessNode{
		ID:           "REQ-Z",
		Title:        "Storage lock z",
		Domain:       "storage",
		Status:       objects.ObjectStatusActive,
		CriteriaRefs: []string{"CRIT-Z"},
	}
	view.requirements["REQ-A"] = &RequirementReadinessNode{
		ID:           "REQ-A",
		Title:        "Storage lock a",
		Domain:       "storage",
		Status:       objects.ObjectStatusActive,
		CriteriaRefs: []string{"CRIT-A"},
	}
	view.requirements["REQ-M"] = &RequirementReadinessNode{
		ID:           "REQ-M",
		Title:        "Storage lock m",
		Domain:       "storage",
		Status:       objects.ObjectStatusActive,
		CriteriaRefs: []string{"CRIT-M"},
	}
	view.evaluateAllPredicatesLocked()
	view.clusterAndSynthesizeLocked()
	view.mu.Unlock()

	for i := 0; i < 20; i++ {
		view.mu.Lock()
		view.clusterAndSynthesizeLocked()
		view.mu.Unlock()

		depleted, cands := view.CheckRunwayReplenishment()
		require.True(t, depleted)
		require.Len(t, cands, 1)
		assert.Equal(t, []string{"REQ-A", "REQ-M", "REQ-Z"}, cands[0].RequirementIDs)

		// Mutate returned candidate slice and struct; must not corrupt view state.
		cands[0].RequirementIDs[0] = "MUTATED"
		cands[0].Domain = "mutated"

		snap := view.GetSnapshot()
		require.NotNil(t, snap)
		assert.Equal(t, []string{"REQ-A", "REQ-M", "REQ-Z"}, snap.SynthesisCandidates[0].RequirementIDs)
		assert.Equal(t, "storage", snap.SynthesisCandidates[0].Domain)

		// Mutate snapshot slices; must not corrupt view state.
		snap.Requirements["REQ-A"].CriteriaRefs[0] = "MUTATED-CRIT"
		snap.Requirements["REQ-A"].MissingElements[0] = "MUTATED-MISSING"
		snap2 := view.GetSnapshot()
		assert.Equal(t, "CRIT-A", snap2.Requirements["REQ-A"].CriteriaRefs[0])
		assert.NotEqual(t, "MUTATED-MISSING", snap2.Requirements["REQ-A"].MissingElements[0])
	}

	require.NoError(t, view.SaveToLiteFile())
}

func TestStrategicReadinessView_ConcurrentCheckAndApplyRaceFree(t *testing.T) {
	view := NewStrategicReadinessView(t.TempDir())
	view.mu.Lock()
	view.requirements["REQ-1"] = &RequirementReadinessNode{
		ID:           "REQ-1",
		Title:        "Storage concurrency",
		Domain:       "storage",
		Status:       objects.ObjectStatusActive,
		CriteriaRefs: []string{"CRIT-1"},
	}
	view.evaluateAllPredicatesLocked()
	view.clusterAndSynthesizeLocked()
	view.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("tpm_test", "reader").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			_, cands := view.CheckRunwayReplenishment()
			if len(cands) > 0 && len(cands[0].RequirementIDs) > 0 {
				cands[0].RequirementIDs[0] = "LOCAL-EDIT"
			}
			_ = view.GetSnapshot()
		}
	})
	goroutinelabels.NewGoroutine("tpm_test", "writer").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 25; i++ {
			view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{
				EventType: lifecycle.EventTypeStatusTransition,
				Kind:      objects.KindPriorityPlan,
				ID:        "PRI-1",
				ToStatus:  objects.ObjectStatusDraft,
			})
		}
	})
	wg.Wait()
}
