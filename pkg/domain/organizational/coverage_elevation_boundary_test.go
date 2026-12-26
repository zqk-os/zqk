package organizational

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type clearingIDRepo struct {
	readObj    map[string]any
	listByKind map[string][]map[string]any
	updatedObj map[string]any
	clearID    bool
}

func (r *clearingIDRepo) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return r.readObj, nil
}

func (r *clearingIDRepo) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if r.clearID {
		obj[objects.FieldKeyID] = ""
	}
	return nil
}

func (r *clearingIDRepo) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, updates map[string]any) error {
	r.updatedObj = updates
	return nil
}

func (r *clearingIDRepo) ListByKind(_ context.Context, _ *pkgctx.SecurityContext, kind string) ([]map[string]any, error) {
	return r.listByKind[kind], nil
}

func TestGetImpactAnalysisStatus_FallbackWhenLifecycleEmpty(t *testing.T) {
	emptyRoot := t.TempDir()
	lcPath := filepath.Join(emptyRoot, paths.ProcessInternalLifecyclesDir, "base_object_lifecycle.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(lcPath), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll lifecycles dir: %v", err)
	}
	if err := fileutil.WriteFile(lcPath, []byte("object_type: base_object\nstatuses: []\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile empty lifecycle: %v", err)
	}

	t.Setenv(zqkenv.TestRoot().Name(), emptyRoot)
	loader := objects.GetGlobalLifecycleLoader()
	loader.ClearCache()
	t.Cleanup(loader.ClearCache)

	got := getImpactAnalysisStatus()
	if got != "draft" && got != "proposed" {
		t.Fatalf("unexpected impact analysis status: %q", got)
	}
}

func TestImpactAnalyzer_NilContextEmptyIDAndExistingAnyRefs(t *testing.T) {
	t.Parallel()

	repo := &clearingIDRepo{
		readObj: map[string]any{
			objects.FieldKeyID:                 "OCH-ANY-001",
			objects.FieldKeyKind:               objects.KindOrganizationalChange,
			objects.FieldKeyChangeType:         "reorg",
			objects.FieldKeyImpactAnalysisRefs: []any{"IMP-PREV-001"},
			objects.FieldKeyAffectedObjects: map[string]any{
				"divisions": []any{"DIV-200"},
			},
		},
		listByKind: map[string][]map[string]any{
			objects.KindGoal: {
				{
					objects.FieldKeyID:          "GOAL-200",
					objects.FieldKeyDivisionRef: "DIV-200",
				},
			},
			objects.KindMilestone: {
				{
					objects.FieldKeyID:          "MIL-200",
					objects.FieldKeyDivisionRef: "DIV-200",
				},
			},
		},
	}

	var nilCtx context.Context
	ia := NewImpactAnalyzer(repo, nil, nil)
	impactID, err := ia.AnalyzeChange(nilCtx, "OCH-ANY-001")
	if err != nil {
		t.Fatalf("AnalyzeChange with nil context failed: %v", err)
	}
	if impactID == "" {
		t.Fatal("expected generated impact analysis ID")
	}

	refs, ok := repo.updatedObj[objects.FieldKeyImpactAnalysisRefs].([]any)
	if !ok || len(refs) != 2 || refs[0] != "IMP-PREV-001" || refs[1] != impactID {
		t.Fatalf("expected existing []any impact_analysis_refs preserved, got %#v", repo.updatedObj[objects.FieldKeyImpactAnalysisRefs])
	}

	emptyIDRepo := &clearingIDRepo{
		clearID: true,
		readObj: map[string]any{
			objects.FieldKeyID:         "OCH-EMPTY-ID",
			objects.FieldKeyKind:       objects.KindOrganizationalChange,
			objects.FieldKeyChangeType: "reorg",
		},
	}
	iaEmpty := NewImpactAnalyzer(emptyIDRepo, nil, nil)
	if _, err := iaEmpty.AnalyzeChange(context.Background(), "OCH-EMPTY-ID"); err == nil || !strings.Contains(err.Error(), "failed to generate ID") {
		t.Fatalf("expected empty generated ID error, got %v", err)
	}
}

func TestFindAffectedZqkObjects_GoalsMilestonesAndNegativeBoundaries(t *testing.T) {
	t.Parallel()

	repo := &clearingIDRepo{
		listByKind: map[string][]map[string]any{
			objects.KindWorkstream: {
				{objects.FieldKeyID: "WS-MATCH", objects.FieldKeyDivisionRef: "DIV-1"},
				{objects.FieldKeyID: "", objects.FieldKeyDivisionRef: "DIV-1"},
			},
			objects.KindGoal: {
				{objects.FieldKeyID: "GOAL-MATCH", objects.FieldKeyDivisionRef: "DIV-1"},
			},
			objects.KindBacklogItem: {
				{objects.FieldKeyID: "BLI-MATCH", "team_ref": []string{"TEAM-1"}},
			},
			objects.KindMilestone: {
				{objects.FieldKeyID: "MIL-MATCH", "team_ref": []any{"domain:organizational:team:TEAM-1"}},
				{objects.FieldKeyID: "MIL-UNRELATED", objects.FieldKeyDivisionRef: "DIV-999"},
			},
		},
	}

	affected, err := findAffectedZqkObjects(context.Background(), repo, nil, map[string]any{
		"divisions": []string{"DIV-1"},
		"teams":     []any{"domain:organizational:team:TEAM-1"},
	})
	if err != nil {
		t.Fatalf("findAffectedZqkObjects error: %v", err)
	}

	for _, key := range []string{"workstreams", "goals", "backlog_items", "milestones"} {
		items, ok := affected[key].([]any)
		if !ok || len(items) != 1 {
			t.Fatalf("expected 1 matched item for %s, got %#v", key, affected[key])
		}
	}
}

func TestFindAffectedZqkObjects_NamespacedChangeMatchesShortIDRef(t *testing.T) {
	t.Parallel()

	repo := &clearingIDRepo{
		listByKind: map[string][]map[string]any{
			objects.KindGoal: {
				{objects.FieldKeyID: "GOAL-SHORT-REF", "team_ref": []any{"TEAM-A"}},
				{objects.FieldKeyID: "GOAL-OTHER-REF", "team_ref": []any{"TEAM-Z"}},
			},
		},
	}

	affected, err := findAffectedZqkObjects(context.Background(), repo, nil, map[string]any{
		"teams": []any{"domain:organizational:team:TEAM-A"},
	})
	if err != nil {
		t.Fatalf("findAffectedZqkObjects error: %v", err)
	}

	goals, ok := affected["goals"].([]any)
	if !ok || len(goals) != 1 || goals[0] != "GOAL-SHORT-REF" {
		t.Fatalf("expected GOAL-SHORT-REF matched via namespaced TEAM-A change, got %#v", affected["goals"])
	}
}
