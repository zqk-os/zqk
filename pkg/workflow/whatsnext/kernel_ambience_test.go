package whatsnext

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestProjectStewardFocus_branchAhead(t *testing.T) {
	t.Parallel()
	got := ProjectStewardFocus(KernelAmbience{Available: true, ObjectComplianceOK: true, BranchAhead: 2}, "")
	if !strings.Contains(got, "branch_ahead=2") || !strings.Contains(got, "push seated") {
		t.Fatalf("expected push-ahead steward, got %q", got)
	}
}

func TestProjectStewardFocus_GhostRefSignal(t *testing.T) {
	t.Parallel()
	amb := KernelAmbience{Available: true, ObjectComplianceOK: true, GhostRefCount: 42}
	got := ProjectStewardFocus(amb, "")
	if !strings.Contains(got, "42 GhostRefs") || !strings.Contains(got, "heal-dangling") {
		t.Fatalf("expected ghost ref signal, got %q", got)
	}
}

func TestProjectStewardFocus_blockingAndDrafts(t *testing.T) {
	t.Parallel()
	amb := KernelAmbience{Available: true, BlockingIssues: 12, DraftPlaneTotal: 69, ObjectComplianceOK: false}
	got := ProjectStewardFocus(amb, "ack_then_continue")
	for _, want := range []string{"12 blocking", "draft plane 69", "inbox unacked", "POL-AGENT-DRAFT-SWEEP-TPM-001"} {
		if !strings.Contains(got, want) {
			t.Fatalf("focus %q missing %q", got, want)
		}
	}
}

func TestProjectStewardFocus_peerDraftNoSweep(t *testing.T) {
	t.Parallel()
	amb := KernelAmbience{
		Available:          true,
		DraftPlaneTotal:    3,
		ObjectComplianceOK: true,
		SeatMode:           SeatModePeerExecution,
	}
	got := ProjectStewardFocus(amb, "")
	if !strings.Contains(got, "sweep apply forbidden without RBAC") {
		t.Fatalf("peer focus must forbid sweep apply: %q", got)
	}
	if strings.Contains(got, "classify then sweep theater") {
		t.Fatalf("peer must not get legacy sweep theater cue: %q", got)
	}
}

func TestProjectStewardFocus_clean(t *testing.T) {
	t.Parallel()
	got := ProjectStewardFocus(KernelAmbience{Available: true, ObjectComplianceOK: true}, "")
	if !strings.Contains(got, "advance active PRI") {
		t.Fatalf("got %q", got)
	}
}

func TestPrependStewardProjection_idempotent(t *testing.T) {
	t.Parallel()
	once := PrependStewardProjection("continue", "12 blocking issues")
	if !strings.HasPrefix(once, stewardProjectionPrefix) {
		t.Fatalf("prefix: %q", once)
	}
	if !strings.Contains(once, "employed_workflows") {
		t.Fatalf("expected workflow ambient cue: %q", once)
	}
	twice := PrependStewardProjection(once, "12 blocking issues")
	if strings.Count(twice, stewardProjectionPrefix) != 1 {
		t.Fatalf("not idempotent: %q", twice)
	}
}

func TestPrependStewardProjection_noStudioPackOntology(t *testing.T) {
	t.Parallel()
	// TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE — stranger whats-next residual
	once := PrependStewardProjection("continue", "peer seat: execute the whats-next priority_plan")
	for _, deny := range []string{"MMORCH", "ORCHESTRATE_PLAN", "cap_orchestrat", "cap_night_duty", "get_current_priority_plan"} {
		if strings.Contains(once, deny) {
			t.Fatalf("stranger seat cue must not contain pack ontology %q: %q", deny, once)
		}
	}
	if !strings.Contains(once, "mesh/subagent/bootstrap") {
		t.Fatalf("expected community workflow family cue: %q", once)
	}
}

func TestProjectStewardFocus_employedWorkflows(t *testing.T) {
	t.Parallel()
	amb := KernelAmbience{
		Available:          true,
		ObjectComplianceOK: true,
		EmployedWorkflows: []EmployedWorkflowHint{
			{ID: "WFL-TPM-AGY-MESH-001", Title: "mesh", Source: "active"},
			{ID: "WFL-SUBAGENT-DISPATCH", Title: "subagent", Source: "related"},
		},
	}
	got := ProjectStewardFocus(amb, "")
	for _, want := range []string{"employed workflows (2)", "WFL-TPM-AGY-MESH-001", "WFL-SUBAGENT-DISPATCH"} {
		if !strings.Contains(got, want) {
			t.Fatalf("focus %q missing %q", got, want)
		}
	}
}

func TestTruncateAndFixtureHelpers(t *testing.T) {
	if workflowSummaryTruncation.Apply("abcd", 3) != "ab…" {
		t.Fatalf("truncate")
	}
	if !isFixtureWorkflow(map[string]any{objects.FieldKeyTitle: "Fixture: workflow #1"}, "WFL-001") {
		t.Fatal("expected fixture")
	}
	_ = zqkenv.EnableStudioPackTools().Unset()
	_ = zqkenv.StudioDogfood().Unset()
	if isCoreOperationalWorkflow("WFL-TPM-AGY-MESH-001") {
		t.Fatal("mesh WFL must stay pack-gated off stranger ambience by default")
	}
	t.Setenv(zqkenv.EnableStudioPackTools().Name(), "1")
	t.Cleanup(func() { _ = zqkenv.EnableStudioPackTools().Unset() })
	if !isCoreOperationalWorkflow("WFL-TPM-AGY-MESH-001") {
		t.Fatal("core mesh when studio pack tools enabled")
	}
}

func TestEnrichStrategicAlignment_andSeatMode(t *testing.T) {
	t.Setenv(zqkenv.EnableStudioPackTools().Name(), "1")
	t.Cleanup(func() { _ = zqkenv.EnableStudioPackTools().Unset() })
	root := t.TempDir()
	dir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "ambient")
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"overall_alignment_score": 91.5,
		"goals_count":             12,
		"goal_work": map[string]any{
			"items_with_goals":    90,
			"items_without_goals": 10,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "align-latest.json"), b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	amb := KernelAmbience{Available: true, ObjectComplianceOK: true}
	EnrichStrategicAlignment(&amb, root)
	if amb.StrategicAlignment == nil || !amb.StrategicAlignment.Available || amb.StrategicAlignment.AlignmentScore != 91.5 {
		t.Fatalf("align=%+v", amb.StrategicAlignment)
	}
	ApplySeatOperatingMode(&amb, "peer-tpm-01", "")
	if amb.SeatMode != SeatModeTPMProcessAdmin {
		t.Fatalf("seat=%q", amb.SeatMode)
	}
	if !strings.Contains(amb.StewardFocus, "TPM seat") || !strings.Contains(amb.StewardFocus, "align score") {
		t.Fatalf("focus=%q", amb.StewardFocus)
	}
	if !strings.Contains(amb.StewardFocus, "do not remint align") {
		t.Fatalf("fresh align cache must not tell TPM to remint: %q", amb.StewardFocus)
	}
	ApplySeatOperatingMode(&amb, "peer-agent-1", "")
	if amb.SeatMode != SeatModePeerExecution {
		t.Fatalf("peer seat=%q", amb.SeatMode)
	}
	got := PrependStewardProjectionForSeat("continue", amb.StewardFocus, amb.SeatMode)
	if !strings.Contains(got, "Peer: run zqk workflow whats-next") {
		t.Fatalf("prepend=%q", got)
	}
}

func TestPrependStewardProjection_strangerPackFree(t *testing.T) {
	_ = zqkenv.EnableStudioPackTools().Unset()
	_ = zqkenv.StudioDogfood().Unset()
	got := PrependStewardProjectionForSeat("continue", "peer seat: execute the whats-next priority_plan", SeatModePeerExecution)
	for _, bad := range []string{"MMORCH", "align-latest", "align cache", "ORCHESTRATE_PLAN", "cap_orchestrat"} {
		if strings.Contains(got, bad) {
			t.Fatalf("stranger projection leaked %q in %q", bad, got)
		}
	}
	if !strings.Contains(got, "Peer: run zqk workflow whats-next") {
		t.Fatalf("prepend=%q", got)
	}
}

func TestLoadKernelAmbience_fromCacheAndDrafts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	logDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		objects.FieldKeySummary: map[string]any{
			"total_objects": 100, "total_issues": 5, "blocking_issues": 2,
			"warnings": 1, "pending_autofix_batches": 0,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(logDir, "system-check.json"), b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(root, paths.ProjectDataDir, paths.ObjectDraftsDir, "backlog_item", "aa")
	if err := fileutil.MkdirAll(draft, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(draft, "BLI-test.yaml"), []byte("id: BLI-test\nkind: backlog_item\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	amb := LoadKernelAmbience(root)
	if !amb.Available || amb.BlockingIssues != 2 {
		t.Fatalf("amb=%+v", amb)
	}
	if amb.DraftPlaneTotal != 1 {
		t.Fatalf("drafts=%d", amb.DraftPlaneTotal)
	}
	if amb.StewardFocus == "" || !strings.Contains(amb.StewardFocus, "2 blocking") {
		t.Fatalf("focus=%q", amb.StewardFocus)
	}
}

func TestProjectStewardFocus_NullPlanCues(t *testing.T) {
	_ = zqkenv.EnableStudioPackTools().Unset()
	_ = zqkenv.StudioDogfood().Unset()

	amb := KernelAmbience{
		Available:          true,
		ObjectComplianceOK: true,
		SeatMode:           SeatModePeerExecution,
		NoActivePlan:       true,
	}
	focus := ProjectStewardFocus(amb, "")
	if strings.Contains(focus, "execute the whats-next priority_plan") || strings.Contains(focus, "claim BLIs") {
		t.Fatalf("null-plan focus must not instruct executing a null plan or claiming BLIs: %q", focus)
	}
	if !strings.Contains(focus, "no active priority_plan") {
		t.Fatalf("expected null-plan cue in focus, got %q", focus)
	}

	projected := PrependStewardProjectionForSeat("groom next cycle", focus, SeatModePeerExecution)
	if strings.Contains(projected, "execute the proposed priority_plan/BLIs") || strings.Contains(projected, "claim open BLIs") {
		t.Fatalf("null-plan projection must not instruct executing a null plan or claiming BLIs: %q", projected)
	}
	if !strings.Contains(projected, "no active priority_plan") {
		t.Fatalf("expected null-plan cue in projection, got %q", projected)
	}
}

func TestLoadKernelAmbience_StaleSystemCheckCacheIgnored(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	logDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	if err := fileutil.MkdirAll(logDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		objects.FieldKeySummary: map[string]any{
			"total_objects": 412, "total_issues": 19, "blocking_issues": 7,
			"warnings": 4, "pending_autofix_batches": 0,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(logDir, "system-check.json")
	if err := fileutil.WriteFile(cachePath, b, paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	// Backdate system-check.json by 22 hours (well beyond SystemCheckCacheTTL).
	staleTime := time.Now().Add(-22 * time.Hour)
	if err := os.Chtimes(cachePath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	amb := LoadKernelAmbience(root)
	if amb.Available {
		t.Fatalf("stale system-check.json must not be marked Available=true: %+v", amb)
	}
	if !amb.CacheStale {
		t.Fatalf("expected CacheStale=true for 22h-old cache: %+v", amb)
	}
	if amb.TotalObjects != 0 || amb.BlockingIssues != 0 || amb.TotalIssues != 0 {
		t.Fatalf("stale counts must not be reported as live truth: total_objects=%d blocking=%d total_issues=%d", amb.TotalObjects, amb.BlockingIssues, amb.TotalIssues)
	}
	if !strings.Contains(strings.ToLower(amb.Note), "stale") {
		t.Fatalf("expected stale note, got %q", amb.Note)
	}
	if !strings.Contains(strings.ToLower(amb.StewardFocus), "stale") {
		t.Fatalf("expected stale cue in StewardFocus, got %q", amb.StewardFocus)
	}
}
