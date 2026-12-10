package internal

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/storage"
)

func TestCountAllKindsParallel_NilAndEmptyGuards(t *testing.T) {
	t.Parallel()

	empty, err := CountAllKindsParallel(nil, nil, nil, nil, nil, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty map for empty kinds, got (%v, %v)", empty, err)
	}
	if _, err := CountAllKindsParallel(nil, nil, nil, nil, []string{"backlog_item"}, nil); err == nil {
		t.Fatal("expected error for nil storage provider")
	}
}

func TestUniqueKindsFromObjectIDs_DeterministicOrder(t *testing.T) {
	t.Parallel()

	ids := []string{"REQ-1", "BLI-1", "GOAL-1", "BLI-2"}
	for i := 0; i < 20; i++ {
		got := uniqueKindsFromObjectIDs(ids)
		if len(got) != 3 || got[0] != "backlog_item" || got[1] != "goal" || got[2] != "requirement" {
			t.Fatalf("iter %d: expected sorted [backlog_item goal requirement], got %v", i, got)
		}
	}
}

func TestGroupResultsAndEnsureObjectID_NilGuards(t *testing.T) {
	t.Parallel()

	ensureObjectID(nil)

	res := &storage.QueryResult{
		Objects: []map[string]any{
			nil,
			{"id": "BLI-1", "kind": "backlog_item", "status": "planned"},
		},
	}
	grouped := groupResults(res, "status")
	if grouped == nil || len(grouped.Groups["planned"]) != 1 {
		t.Fatalf("expected 1 grouped object skipping nil entry, got %+v", grouped)
	}
}
