package agentclaim

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

type claimMemStore struct {
	storage.ObjectStorageProvider
	mu   sync.Mutex
	seq  int
	objs map[string]map[string]any
}

func newClaimMemStore(tasks ...map[string]any) *claimMemStore {
	m := &claimMemStore{objs: map[string]map[string]any{}}
	for _, task := range tasks {
		id, _ := task[objects.FieldKeyID].(string)
		m.objs[id] = task
	}
	return m
}

func (m *claimMemStore) Read(ctx context.Context, sec *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objs[id]
	if !ok {
		return nil, errfmt.Errorf("not found")
	}
	cp := make(map[string]any, len(o))
	for k, v := range o {
		cp[k] = v
	}
	return cp, nil
}

func (m *claimMemStore) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, updates map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	o, ok := m.objs[id]
	if !ok {
		return errfmt.Errorf("not found")
	}
	if expected := strings.TrimSpace(objects.StringField(updates, storage.FieldKeyExpectedUpdatedAt)); expected != "" {
		if objects.StringField(o, objects.FieldKeyUpdatedAt) != expected {
			return storage.ErrVersionConflict
		}
	}
	for k, v := range updates {
		if k == storage.FieldKeyExpectedUpdatedAt {
			continue
		}
		o[k] = v
	}
	return nil
}

func (m *claimMemStore) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, _ := obj[objects.FieldKeyID].(string)
	id = strings.TrimSpace(id)
	if id == "" {
		m.seq++
		id = fmt.Sprintf("ATK-mem-%d", m.seq)
		obj[objects.FieldKeyID] = id
	}
	if _, ok := obj[objects.FieldKeyKind]; !ok {
		obj[objects.FieldKeyKind] = objects.KindAgentTask
	}
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		cp[k] = v
	}
	m.objs[id] = cp
	return nil
}

func (m *claimMemStore) List(ctx context.Context, sec *pkgctx.SecurityContext, st *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := &storage.QueryResult{}
	for _, o := range m.objs {
		if filter.Kind != "" && objects.StringField(o, objects.FieldKeyKind) != filter.Kind {
			continue
		}
		cp := make(map[string]any, len(o))
		for k, v := range o {
			cp[k] = v
		}
		out.Objects = append(out.Objects, cp)
	}
	return out, nil
}

func TestTryClaim_ContentionAndIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:   "ATK-1",
		objects.FieldKeyKind: objects.KindAgentTask,
	})

	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err != nil || !res.Claimed {
		t.Fatalf("first claim: %#v err=%v", res, err)
	}

	res2, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err != nil || !res2.Claimed || res2.Reason != "already_held" {
		t.Fatalf("idempotent: %#v err=%v", res2, err)
	}

	_, err = TryClaim(ctx, store, sec, "ATK-1", "agent-b")
	if err == nil {
		t.Fatal("expected contention error")
	}

	rel, err := Release(ctx, store, sec, "ATK-1", "agent-a", false)
	if err != nil || !rel.Released {
		t.Fatalf("release: %#v err=%v", rel, err)
	}

	res3, err := TryClaim(ctx, store, sec, "ATK-1", "agent-b")
	if err != nil || !res3.Claimed {
		t.Fatalf("reclaim after release: %#v err=%v", res3, err)
	}
}

func TestTryClaim_RefusesNonOccupiableKind(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:   "GOAL-1",
		objects.FieldKeyKind: objects.KindGoal,
	})

	res, err := TryClaim(ctx, store, sec, "GOAL-1", "agent-a")
	if err == nil || res.Reason != "not_occupiable" {
		t.Fatalf("expected not_occupiable error, got: %#v, err=%v", res, err)
	}

	rel, err := Release(ctx, store, sec, "GOAL-1", "agent-a", false)
	if err == nil || rel.Reason != "not_occupiable" {
		t.Fatalf("expected not_occupiable error on release, got: %#v, err=%v", rel, err)
	}
}

func TestEnforceTrunkTipFreshness_FailClosed(t *testing.T) {
	orig := gitOutput
	t.Cleanup(func() { gitOutput = orig })

	gitOutput = func(root string, args ...string) (string, error) {
		return "", errfmt.Errorf("git command failed injected error")
	}

	err := enforceTrunkTipFreshness(context.Background(), "/tmp")
	if err == nil {
		t.Fatal("expected fail-closed error when git fails")
	}
	if !strings.Contains(err.Error(), "fail-closed gate") {
		t.Fatalf("expected fail-closed gate message, got %v", err)
	}

	gitOutput = func(root string, args ...string) (string, error) {
		if args[0] == "merge-base" {
			return "old-commit", nil
		}
		if args[0] == "rev-parse" && args[1] == "main" {
			return "main-tip", nil
		}
		if args[0] == "rev-parse" && args[1] == "HEAD" {
			return "new-commit", nil
		}
		return "", nil
	}
	err = enforceTrunkTipFreshness(context.Background(), "/tmp")
	if err == nil {
		t.Fatal("expected error when branch is stale")
	}
	if !strings.Contains(err.Error(), "claim requires branching from current trunk tip (main)") {
		t.Fatalf("expected stale branch error, got %v", err)
	}
}

func TestTryClaim_RecordsBranchRef(t *testing.T) {
	orig := gitOutput
	t.Cleanup(func() { gitOutput = orig })

	gitOutput = func(root string, args ...string) (string, error) {
		if args[0] == "merge-base" {
			return "same-commit", nil
		}
		if args[0] == "rev-parse" && args[1] == "main" {
			return "same-commit", nil
		}
		if args[0] == "rev-parse" && len(args) == 2 && args[1] == "HEAD" {
			return "same-commit", nil
		}
		if args[0] == "rev-parse" && len(args) == 3 && args[1] == "--abbrev-ref" && args[2] == "HEAD" {
			return "feature/test-branch", nil
		}
		return "", nil
	}

	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:   "ATK-1",
		objects.FieldKeyKind: objects.KindAgentTask,
	})

	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a", ClaimOptions{ProjectRoot: "/tmp"})
	if err != nil || !res.Claimed {
		t.Fatalf("claim failed: %v", err)
	}

	task, _ := store.Read(ctx, sec, "ATK-1")
	if task[objects.FieldKeyBranchName] != "feature/test-branch" {
		t.Fatalf("expected branch_name 'feature/test-branch', got %v", task[objects.FieldKeyBranchName])
	}
}

func TestTryClaim_RefusesConceptual(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:     "ATK-1",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusConceptual,
	})
	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err == nil || res.Reason != "not_dispatched" {
		t.Fatalf("proposed claim: %#v err=%v", res, err)
	}
}

func TestTryClaim_ApprovedHopsInProgress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:     "ATK-1",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	})
	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err != nil || !res.Claimed {
		t.Fatalf("approved claim: %#v err=%v", res, err)
	}
	task, _ := store.Read(ctx, sec, "ATK-1")
	if task[objects.FieldKeyStatus] != objects.ObjectStatusInProgress {
		t.Fatalf("claim must fire approved→in_progress, got %v", task[objects.FieldKeyStatus])
	}
}

func TestTryClaim_RefusesWhenParentBacklogComplete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()
	store := newClaimMemStore(
		map[string]any{
			objects.FieldKeyID:             "ATK-1",
			objects.FieldKeyKind:           objects.KindAgentTask,
			objects.FieldKeyStatus:         objects.ObjectStatusApproved,
			objects.FieldKeyBacklogItemRef: "BLI-1",
		},
		map[string]any{
			objects.FieldKeyID:     "BLI-1",
			objects.FieldKeyKind:   objects.KindBacklogItem,
			objects.FieldKeyStatus: objects.ObjectStatusComplete,
		},
	)
	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err == nil || res.Reason != "parent_terminal" {
		t.Fatalf("parent complete: %#v err=%v", res, err)
	}
}

func TestTryClaim_EstimatedEffortDefaultAndOverride(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_ = objects.GetGlobalLifecycleLoader().EnsureReady(ctx)
	sec := pkgctx.NewSystemSecurityContext()

	// 1. Task without estimated_effort gets default "2h" on claim
	store := newClaimMemStore(map[string]any{
		objects.FieldKeyID:     "ATK-1",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	})
	res, err := TryClaim(ctx, store, sec, "ATK-1", "agent-a")
	if err != nil || !res.Claimed {
		t.Fatalf("claim failed: %v", err)
	}
	task, _ := store.Read(ctx, sec, "ATK-1")
	if task[objects.FieldKeyEstimatedEffort] != "2h" {
		t.Fatalf("expected default estimated_effort 2h, got %v", task[objects.FieldKeyEstimatedEffort])
	}

	// 2. Task claimed with explicit EstimatedEffort option
	store2 := newClaimMemStore(map[string]any{
		objects.FieldKeyID:     "ATK-2",
		objects.FieldKeyKind:   objects.KindAgentTask,
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	})
	res2, err := TryClaim(ctx, store2, sec, "ATK-2", "agent-b", ClaimOptions{EstimatedEffort: "4h"})
	if err != nil || !res2.Claimed {
		t.Fatalf("claim failed: %v", err)
	}
	task2, _ := store2.Read(ctx, sec, "ATK-2")
	if task2[objects.FieldKeyEstimatedEffort] != "4h" {
		t.Fatalf("expected estimated_effort 4h, got %v", task2[objects.FieldKeyEstimatedEffort])
	}

	// 3. Task with existing effort preserves it if option is empty
	store3 := newClaimMemStore(map[string]any{
		objects.FieldKeyID:              "ATK-3",
		objects.FieldKeyKind:            objects.KindAgentTask,
		objects.FieldKeyStatus:          objects.ObjectStatusApproved,
		objects.FieldKeyEstimatedEffort: "1d",
	})
	res3, err := TryClaim(ctx, store3, sec, "ATK-3", "agent-c")
	if err != nil || !res3.Claimed {
		t.Fatalf("claim failed: %v", err)
	}
	task3, _ := store3.Read(ctx, sec, "ATK-3")
	if task3[objects.FieldKeyEstimatedEffort] != "1d" {
		t.Fatalf("expected preserved estimated_effort 1d, got %v", task3[objects.FieldKeyEstimatedEffort])
	}
}

func TestTryClaim_RefusesPausedAndBlockedPlan_GH3689(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := objects.GetGlobalLifecycleLoader().EnsureReady(ctx); err != nil {
		t.Fatalf("lifecycle loader: %v", err)
	}
	sec := pkgctx.NewSystemSecurityContext()

	t.Run("direct_priority_plan_ref_paused_and_blocked", func(t *testing.T) {
		for _, haltedStatus := range []string{objects.ObjectStatusPaused, objects.ObjectStatusBlocked} {
			store := newClaimMemStore(
				map[string]any{
					objects.FieldKeyID:              "ATK-HALTD-" + haltedStatus,
					objects.FieldKeyKind:            objects.KindAgentTask,
					objects.FieldKeyStatus:          objects.ObjectStatusApproved,
					objects.FieldKeyPriorityPlanRef: "PRI-HALTD-" + haltedStatus,
				},
				map[string]any{
					objects.FieldKeyID:     "PRI-HALTD-" + haltedStatus,
					objects.FieldKeyKind:   objects.KindPriorityPlan,
					objects.FieldKeyStatus: haltedStatus,
				},
			)
			res, err := TryClaim(ctx, store, sec, "ATK-HALTD-"+haltedStatus, "agent-a")
			if err == nil || res.Claimed || res.Reason != "plan_halted" {
				t.Fatalf("expected plan_halted refusal for %s plan, got res=%#v err=%v", haltedStatus, res, err)
			}
		}
	})

	t.Run("indirect_via_backlog_item_paused_refused_then_active_allowed", func(t *testing.T) {
		store := newClaimMemStore(
			map[string]any{
				objects.FieldKeyID:             "ATK-INDIRECT",
				objects.FieldKeyKind:           objects.KindAgentTask,
				objects.FieldKeyStatus:         objects.ObjectStatusApproved,
				objects.FieldKeyBacklogItemRef: "BLI-INDIRECT",
			},
			map[string]any{
				objects.FieldKeyID:              "BLI-INDIRECT",
				objects.FieldKeyKind:            objects.KindBacklogItem,
				objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
				objects.FieldKeyPriorityPlanRef: "PRI-INDIRECT",
			},
			map[string]any{
				objects.FieldKeyID:     "PRI-INDIRECT",
				objects.FieldKeyKind:   objects.KindPriorityPlan,
				objects.FieldKeyStatus: objects.ObjectStatusPaused,
			},
		)
		res, err := TryClaim(ctx, store, sec, "ATK-INDIRECT", "agent-a")
		if err == nil || res.Claimed || res.Reason != "plan_halted" {
			t.Fatalf("expected plan_halted refusal via backlog_item, got res=%#v err=%v", res, err)
		}

		// Resuming the plan to in_progress allows the claim to succeed.
		if err := store.Update(ctx, sec, "PRI-INDIRECT", map[string]any{objects.FieldKeyStatus: objects.ObjectStatusInProgress}); err != nil {
			t.Fatalf("resume plan: %v", err)
		}
		res, err = TryClaim(ctx, store, sec, "ATK-INDIRECT", "agent-a")
		if err != nil || !res.Claimed {
			t.Fatalf("expected claim to succeed when plan is in_progress, got res=%#v err=%v", res, err)
		}
	})
}
