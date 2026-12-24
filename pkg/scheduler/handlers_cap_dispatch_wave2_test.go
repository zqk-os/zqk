package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

type wave2CapStorageCtx = pkgctx.StorageContext

type wave2CapStorage struct {
	storagepkg.ObjectStorageProvider
	mu        sync.Mutex
	listed    map[string][]map[string]any
	byID      map[string]map[string]any
	created   []map[string]any
	listErr   error
	createErr error
	nilList   bool
}

func (m *wave2CapStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *wave2CapStorageCtx, filter storagepkg.ListFilter) (*storagepkg.QueryResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.listErr != nil {
		return nil, m.listErr
	}
	if m.nilList {
		return nil, nil
	}
	if objs, ok := m.listed[filter.Kind]; ok {
		return &storagepkg.QueryResult{Objects: objs}, nil
	}
	return &storagepkg.QueryResult{}, nil
}

func (m *wave2CapStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if obj, ok := m.byID[id]; ok {
		return obj, nil
	}
	return nil, errors.New("wave2 cap object not found: " + id)
}

func (m *wave2CapStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.createErr != nil {
		return m.createErr
	}
	m.created = append(m.created, obj)
	return nil
}

func (m *wave2CapStorage) createdCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.created)
}

func writeWave2FakeCLI(t *testing.T, dir, name, script string) string {
	t.Helper()
	exe := filepath.Join(dir, name)
	if err := fileutil.WriteDurableExecutableFile(exe, []byte(script)); err != nil {
		t.Fatalf("write fake CLI %s failed: %v", name, err)
	}
	return exe
}

func newWave2CapHandler(root string, store storagepkg.ObjectStorageProvider) *CapOrchestratorHandler {
	return &CapOrchestratorHandler{
		storage:     store,
		projectRoot: root,
		logger:      logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem)),
	}
}

func runWave2Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func makeWave2ShovelReadyItem(id, planID, wsID string) map[string]any {
	return map[string]any{
		objects.FieldKeyID:              id,
		objects.FieldKeyKind:            "backlog_item",
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeyWorkstreamRef:   wsID,
		objects.FieldKeyRequirementRefs: []any{"req-wave2-a"},
		objects.FieldKeyCriteriaRefs:    []any{"crit-wave2-a"},
		objects.FieldKeyEstimatedEffort: "small",
		objects.FieldKeyPersonaRef:      "per-wave2-eng",
		objects.FieldKeyTags:            []any{"vocabulary_scheme:coder"},
	}
}

func TestWave2_CapDispatch_EmptyFetchParseAndTerminalPaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	h := newWave2CapHandler(root, &wave2CapStorage{})

	// Empty planID returns nil immediately.
	if err := h.executeDispatchStage(context.Background(), "/bin/false", "", "cap_stage_planning", nil, false); err != nil {
		t.Fatalf("expected nil for empty planID, got %v", err)
	}

	// Failing CLI fetch returns wrapped error.
	failCLI := writeWave2FakeCLI(t, root, "fail.sh", "#!/bin/sh\necho boom\nexit 1\n")
	if err := h.executeDispatchStage(context.Background(), failCLI, "plan-fetch-err", "cap_stage_planning", nil, false); err == nil {
		t.Fatalf("expected fetch error when CLI exits non-zero")
	}

	// Malformed JSON output returns parse error.
	badJSONCLI := writeWave2FakeCLI(t, root, "badjson.sh", "#!/bin/sh\necho '{not-json'\nexit 0\n")
	if err := h.executeDispatchStage(context.Background(), badJSONCLI, "plan-bad-json", "cap_stage_planning", nil, false); err == nil {
		t.Fatalf("expected parse error for invalid JSON")
	}

	// Terminal plan statuses (complete, archived, priority_plan_complete) return nil.
	terminalPayloads := []string{
		`{"id":"plan-term","status":"complete"}`,
		`{"id":"plan-term","status":"archived"}`,
		`{"id":"plan-term","status":"active","priority_plan_complete":true}`,
	}
	for i, payload := range terminalPayloads {
		cli := writeWave2FakeCLI(t, root, "term-"+string(rune('a'+i))+".sh", "#!/bin/sh\necho '"+payload+"'\nexit 0\n")
		if err := h.executeDispatchStage(context.Background(), cli, "plan-term", "cap_stage_planning", nil, false); err != nil {
			t.Fatalf("expected nil for terminal payload %s, got %v", payload, err)
		}
	}

	// Utility helper boundary checks.
	if ids := capDispatchPlanIDs("", []whatsnext.WhatsNextPriorityPlan{{ID: ""}, {ID: "plan-1"}, {ID: "plan-1"}}); len(ids) != 1 || ids[0] != "plan-1" {
		t.Fatalf("unexpected capDispatchPlanIDs result: %v", ids)
	}
	if minted := mintAgentTaskID(); !strings.HasPrefix(minted, "ATK-") {
		t.Fatalf("expected ATK- prefix, got %q", minted)
	}
}

func TestWave2_CapDispatch_LeadGuardsAndRoutedWorkstreams(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	planCLI := writeWave2FakeCLI(t, root, "plan.sh", "#!/bin/sh\necho '{\"id\":\"plan-lead\",\"status\":\"active\"}'\nexit 0\n")

	// 1. Lead plan with only completed BLIs triggers ATTN empty-column.
	emptyStore := &wave2CapStorage{
		listed: map[string][]map[string]any{
			"backlog_item": {
				{
					objects.FieldKeyID:              "item-done",
					objects.FieldKeyPriorityPlanRef: "plan-lead",
					objects.FieldKeyStatus:          objects.ObjectStatusComplete,
				},
			},
		},
	}
	hEmpty := newWave2CapHandler(root, emptyStore)
	if err := hEmpty.executeDispatchStage(context.Background(), planCLI, "plan-lead", "cap_stage_orchestrating", nil, true); err == nil || !strings.Contains(err.Error(), "empty-column") {
		t.Fatalf("expected empty-column error, got %v", err)
	}

	// 2. Lead plan with open but non-shovel-ready BLI triggers ATTN dor-gap.
	dorStore := &wave2CapStorage{
		listed: map[string][]map[string]any{
			"backlog_item": {
				{
					objects.FieldKeyID:              "item-incomplete",
					objects.FieldKeyPriorityPlanRef: "plan-lead",
					objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
				},
			},
		},
	}
	hDor := newWave2CapHandler(root, dorStore)
	if err := hDor.executeDispatchStage(context.Background(), planCLI, "plan-lead", "cap_stage_orchestrating", nil, true); err == nil || !strings.Contains(err.Error(), "dor-gap") {
		t.Fatalf("expected dor-gap error, got %v", err)
	}

	// 3. Routed dispatch with mixed shovel-ready, open-ATK reuse, non-shovel-ready skip, empty-task workstream, and unassigned BLI.
	routedStore := &wave2CapStorage{
		listed: map[string][]map[string]any{
			"workstream": {
				{objects.FieldKeyID: "", objects.FieldKeyPriorityPlanRef: "plan-lead"},
				{objects.FieldKeyID: "ws-empty", objects.FieldKeyPriorityPlanRefs: "plan-lead"},
				{objects.FieldKeyID: "ws-main", objects.FieldKeyPriorityPlanRef: "plan-lead"},
			},
			"backlog_item": {
				makeWave2ShovelReadyItem("item-ready-new", "plan-lead", "ws-main"),
				makeWave2ShovelReadyItem("item-ready-reuse", "plan-lead", "ws-main"),
				{
					objects.FieldKeyID:              "item-unready",
					objects.FieldKeyPriorityPlanRef: "plan-lead",
					objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
					objects.FieldKeyTags:            []any{"vocabulary_scheme:qa"},
				},
			},
		},
	}
	shared := &capDispatchShared{
		openAGI: &openAgentInstructionIndex{byPlanPersona: make(map[string][]string)},
		openATK: &openAgentTaskIndex{planTask: make(map[string]struct{})},
	}
	shared.openATK.remember("plan-lead", "item-ready-reuse")
	hRouted := newWave2CapHandler(root, routedStore)
	if err := hRouted.executeDispatchStage(context.Background(), planCLI, "plan-lead", "cap_stage_orchestrating", shared, true); err != nil {
		t.Fatalf("expected routed dispatch to succeed, got %v", err)
	}
}

func TestWave2_CapDispatch_TeamPersonasSkillBoundAndAGIMintPaths(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// CLI resolves priority plan with team_configuration_ref and returns persona_allocations with count=2.
	teamCLI := writeWave2FakeCLI(t, root, "team.sh", `#!/bin/sh
if [ "$3" = "team_configuration" ]; then
  echo '{"id":"team-w2","persona_allocations":[{"persona_ref":"per-bound","count":2},{"persona_ref":"per-unbound","count":1},{"persona_ref":"per-missing","count":1}]}'
  exit 0
fi
echo '{"id":"plan-team","status":"active","team_configuration_ref":"team-w2"}'
exit 0
`)

	store := &wave2CapStorage{
		byID: map[string]map[string]any{
			"ASK-w2-skill": {
				objects.FieldKeyID:     "ASK-w2-skill",
				objects.FieldKeyStatus: "active",
			},
			"per-bound": {
				objects.FieldKeyID:             "per-bound",
				objects.FieldKeyAgentSkillRefs: []any{"ASK-w2-skill"},
			},
			"per-unbound": {
				objects.FieldKeyID: "per-unbound",
			},
		},
	}
	h := newWave2CapHandler(root, store)
	if err := h.executeDispatchStage(context.Background(), teamCLI, "plan-team", "cap_stage_design", nil, false); err != nil {
		t.Fatalf("team dispatch failed: %v", err)
	}
	// count=2 for per-bound mints once and deduplicates via in-tick claimed sync.Map.
	if got := store.createdCount(); got != 1 {
		t.Fatalf("expected 1 AGI minted (1 in-tick dedup), got %d", got)
	}

	// Second call with shared openAGI containing per-bound exercises open-AGI reuse branch.
	shared := &capDispatchShared{
		openAGI: &openAgentInstructionIndex{byPlanPersona: make(map[string][]string)},
		openATK: &openAgentTaskIndex{planTask: make(map[string]struct{})},
	}
	shared.openAGI.remember("plan-team", "per-bound", "cap_stage_design")
	if err := h.executeDispatchStage(context.Background(), teamCLI, "plan-team", "cap_stage_design", shared, false); err != nil {
		t.Fatalf("reuse dispatch failed: %v", err)
	}
	if got := store.createdCount(); got != 1 {
		t.Fatalf("expected reuse to avoid new AGI create, got %d", got)
	}

	// Fallback persona_refs, persona_ref, persona_id, unbound-only skip, and storage Create error.
	refPayloads := []struct {
		name      string
		jsonBody  string
		createErr error
	}{
		{name: "persona_refs_unbound", jsonBody: `{"id":"plan-p1","status":"active","persona_refs":["per-unbound"]}`},
		{name: "persona_ref_create_err", jsonBody: `{"id":"plan-p2","status":"active","persona_ref":"per-bound"}`, createErr: errors.New("storage create failed")},
		{name: "persona_id_fallback", jsonBody: `{"id":"plan-p3","status":"active","persona_id":"per-bound"}`},
	}
	for _, tc := range refPayloads {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			subRoot := t.TempDir()
			cli := writeWave2FakeCLI(t, subRoot, "cli.sh", "#!/bin/sh\necho '"+tc.jsonBody+"'\nexit 0\n")
			subStore := &wave2CapStorage{
				byID:      store.byID,
				createErr: tc.createErr,
			}
			subHandler := newWave2CapHandler(subRoot, subStore)
			if err := subHandler.executeDispatchStage(context.Background(), cli, "plan-ref", "cap_stage_design", nil, false); err != nil {
				t.Fatalf("executeDispatchStage(%s) unexpected error: %v", tc.name, err)
			}
		})
	}
}

func TestWave2_CapDispatch_ResumePendingVerificationTasks(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// 1. Nil storage with empty project root returns fail-closed error.
	hNil := newWave2CapHandler("", nil)
	if err := hNil.resumePendingVerificationTasks(context.Background(), "/bin/true", "plan-nil"); err == nil {
		t.Fatalf("expected error when continuation storage is nil")
	}

	// 2. List error and nil QueryResult boundaries.
	hListErr := newWave2CapHandler(root, &wave2CapStorage{listErr: errors.New("list failed")})
	if err := hListErr.resumePendingVerificationTasks(context.Background(), "/bin/true", "plan-err"); err == nil {
		t.Fatalf("expected wrapped list error")
	}
	hNilRes := newWave2CapHandler(root, &wave2CapStorage{nilList: true})
	if err := hNilRes.resumePendingVerificationTasks(context.Background(), "/bin/true", "plan-nilres"); err != nil {
		t.Fatalf("expected nil for nil QueryResult, got %v", err)
	}

	// 3. Pending task with missing commit_hashes fails closed.
	hNoCommits := newWave2CapHandler(root, &wave2CapStorage{
		listed: map[string][]map[string]any{
			objects.KindAgentTask: {{objects.FieldKeyID: "task-nocommit"}},
		},
	})
	if err := hNoCommits.resumePendingVerificationTasks(context.Background(), "/bin/true", "plan-nc"); err == nil || !strings.Contains(err.Error(), "no durable commit evidence") {
		t.Fatalf("expected no durable commit evidence error, got %v", err)
	}

	// 4. Hermetic git repo for unmerged commit, dirty worktree, clean worktree + sync-loop failure/success.
	repo := t.TempDir()
	runWave2Git(t, repo, "init", "-b", "main")
	runWave2Git(t, repo, "config", "user.email", "wave2@example.com")
	runWave2Git(t, repo, "config", "user.name", "Wave2 Tester")
	if err := fileutil.WriteFile(filepath.Join(repo, "README.md"), []byte("init\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write readme failed: %v", err)
	}
	runWave2Git(t, repo, "add", "README.md")
	runWave2Git(t, repo, "commit", "-m", "initial commit")
	baseCommit := runWave2Git(t, repo, "rev-parse", "HEAD")
	planID := "plan-git-w2"
	runWave2Git(t, repo, "branch", "integration/"+planID)

	// Unmerged commit awaits integration and wakes TPM without failing.
	hUnmerged := newWave2CapHandler(repo, &wave2CapStorage{
		listed: map[string][]map[string]any{
			objects.KindAgentTask: {{
				objects.FieldKeyID:           "task-unmerged",
				objects.FieldKeyCommitHashes: []any{"0000000000000000000000000000000000000000"},
			}},
		},
	})
	if err := hUnmerged.resumePendingVerificationTasks(context.Background(), "/bin/true", planID); err != nil {
		t.Fatalf("expected unmerged commit to await integration without error, got %v", err)
	}

	// Merged commit with dirty worktree fails closed.
	taskID := "task-merged-w2"
	wtPath := paths.AgentWorktreeDir(repo, taskID)
	if err := fileutil.MkdirAll(filepath.Dir(wtPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir worktree parent failed: %v", err)
	}
	runWave2Git(t, repo, "worktree", "add", "--detach", wtPath, baseCommit)
	dirtyFile := filepath.Join(wtPath, "dirty.txt")
	if err := fileutil.WriteFile(dirtyFile, []byte("uncommitted"), paths.FilePerm644); err != nil {
		t.Fatalf("write dirty file failed: %v", err)
	}
	mergedStore := &wave2CapStorage{
		listed: map[string][]map[string]any{
			objects.KindAgentTask: {{
				objects.FieldKeyID:           taskID,
				objects.FieldKeyCommitHashes: []any{baseCommit},
			}},
		},
	}
	hMerged := newWave2CapHandler(repo, mergedStore)
	if err := hMerged.resumePendingVerificationTasks(context.Background(), "/bin/true", planID); err == nil || !strings.Contains(err.Error(), "is dirty") {
		t.Fatalf("expected dirty worktree error, got %v", err)
	}

	// Clean worktree is removed; failing sync-loop surfaces error, succeeding sync-loop reconciles cleanly.
	if err := fileutil.Remove(dirtyFile); err != nil {
		t.Fatalf("remove dirty file failed: %v", err)
	}
	failSync := writeWave2FakeCLI(t, root, "sync-fail.sh", "#!/bin/sh\necho sync-err\nexit 1\n")
	if err := hMerged.resumePendingVerificationTasks(context.Background(), failSync, planID); err == nil || !strings.Contains(err.Error(), "reconcile pending verification task") {
		t.Fatalf("expected sync-loop failure error, got %v", err)
	}
	okSync := writeWave2FakeCLI(t, root, "sync-ok.sh", "#!/bin/sh\nexit 0\n")
	if err := hMerged.resumePendingVerificationTasks(context.Background(), okSync, planID); err != nil {
		t.Fatalf("expected clean reconciliation to succeed, got %v", err)
	}
}
