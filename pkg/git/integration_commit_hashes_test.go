package git

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type recordingGitStore struct {
	storage.NoopObjectStorage
	updatedIDs []string
	updates    map[string]map[string]any
}

func (s *recordingGitStore) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	return map[string]any{
		objects.FieldKeyID:           id,
		objects.FieldKeyCommitHashes: []any{"existing-hash"},
	}, nil
}

func (s *recordingGitStore) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	s.updatedIDs = append(s.updatedIDs, id)
	if s.updates == nil {
		s.updates = make(map[string]map[string]any)
	}
	s.updates[id] = updates
	return nil
}

func TestUpdateWorkItemsWithCommit_OnlyUpdatesBacklogItems(t *testing.T) {
	store := &recordingGitStore{}
	svc := NewCommitIntegrationService(t.TempDir(), store, &pkgctx.SecurityContext{})

	commit := &Commit{
		Hash:            "abc1234",
		BacklogItemRefs: []string{"BLI-101"},
		MilestoneRefs:   []string{"MIL-202"},
		GoalRefs:        []string{"GOAL-303"},
	}

	if err := svc.updateWorkItemsWithCommit(context.Background(), commit); err != nil {
		t.Fatalf("updateWorkItemsWithCommit returned unexpected error: %v", err)
	}

	if len(store.updatedIDs) != 1 || store.updatedIDs[0] != "BLI-101" {
		t.Fatalf("expected only BLI-101 to receive commit_hashes update, got %v", store.updatedIDs)
	}

	gotHashes, ok := store.updates["BLI-101"][objects.FieldKeyCommitHashes].([]string)
	if !ok {
		t.Fatalf("expected commit_hashes []string on BLI-101, got %T", store.updates["BLI-101"][objects.FieldKeyCommitHashes])
	}
	if len(gotHashes) != 2 || gotHashes[0] != "existing-hash" || gotHashes[1] != "abc1234" {
		t.Fatalf("unexpected commit_hashes on BLI-101: %v", gotHashes)
	}
}
