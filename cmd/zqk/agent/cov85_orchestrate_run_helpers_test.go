package agent

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
)

var errCov85Orch = errors.New("cov85 orchestrate storage failure")

// cov85OrchStorage is an in-memory provider for orchestrate helper tests.
type cov85OrchStorage struct {
	storage.ObjectStorageProvider
	objs      map[string]map[string]any
	listErr   error
	createErr error
	created   []map[string]any
}

func (s *cov85OrchStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *cov85OrchStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	res := &storage.QueryResult{}
	for _, obj := range s.objs {
		if filter.Kind == "" || koi.GetString(obj, objects.FieldKeyKind) == filter.Kind {
			res.Objects = append(res.Objects, obj)
		}
	}
	return res, nil
}

func (s *cov85OrchStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, obj)
	return nil
}

func cov85Obj(id, kind, status string, extra map[string]any) map[string]any {
	obj := map[string]any{objects.FieldKeyID: id, objects.FieldKeyKind: kind, objects.FieldKeyStatus: status}
	for k, v := range extra {
		obj[k] = v
	}
	return obj
}

func cov85Sec() *pkgctx.SecurityContext { return pkgctx.NewSystemSecurityContext() }

func TestCov85LocalSkillIDByTitle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"ASK-OTHER": cov85Obj("ASK-OTHER", objects.KindAgentSkill, "active", map[string]any{objects.FieldKeyTitle: "Other"}),
		"ASK-AST":   cov85Obj(" ASK-AST ", objects.KindAgentSkill, "active", map[string]any{objects.FieldKeyTitle: "  go ast EXPERT "}),
	}}
	assert.Equal(t, "ASK-AST", localSkillIDByTitle(ctx, sp, cov85Sec(), "Go AST Expert"))
	assert.Empty(t, localSkillIDByTitle(ctx, sp, cov85Sec(), "Missing Skill"))
	assert.Empty(t, localSkillIDByTitle(ctx, sp, cov85Sec(), "   "))
	assert.Empty(t, localSkillIDByTitle(ctx, nil, cov85Sec(), "Go AST Expert"))
	assert.Empty(t, localSkillIDByTitle(ctx, &cov85OrchStorage{listErr: errCov85Orch}, cov85Sec(), "Go AST Expert"))
}

func TestCov85VerifyBLITDDReady_CriteriaCoverage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"TST-READY":   cov85Obj("TST-READY", objects.KindTestCase, "active", nil),
		"TST-BLOCKED": cov85Obj("TST-BLOCKED", objects.KindTestCase, "archived", nil),
		"CRIT-VIA-TC": cov85Obj("CRIT-VIA-TC", objects.KindCriteria, "active", map[string]any{objects.FieldKeyTestCaseRefs: []any{"TST-MISSING", "TST-BLOCKED", "TST-READY"}}),
		"CRIT-STALE":  cov85Obj("CRIT-STALE", objects.KindCriteria, "active", map[string]any{objects.FieldKeyTestCaseRefs: []any{"TST-BLOCKED"}}),
	}}
	cases := []struct {
		name string
		item map[string]any
		want bool
	}{
		{"nil item", nil, false},
		{"direct ready test without criteria", map[string]any{objects.FieldKeyTestCaseRefs: []any{"TST-READY"}}, true},
		{"only non-ready direct test", map[string]any{objects.FieldKeyTestCaseRefs: []any{"TST-BLOCKED"}}, false},
		{"criterion covered through its own test refs", map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-VIA-TC"}}, true},
		{"criterion with only non-ready tests", map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-VIA-TC", "CRIT-STALE"}}, false},
		{"unreadable criterion", map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-GONE"}}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, verifyBLITDDReady(ctx, sp, cov85Sec(), tc.item), tc.name)
	}
}

func TestCov85IsBlockedByUnverifiedUpstream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"BLI-OPEN":      cov85Obj("BLI-OPEN", objects.KindBacklogItem, "in_progress", map[string]any{objects.FieldKeyArtifacts: []any{"a.go"}}),
		"BLI-NOART":     cov85Obj("BLI-NOART", objects.KindBacklogItem, objects.ObjectStatusComplete, nil),
		"BLI-VALIDATED": cov85Obj("BLI-VALIDATED", objects.KindBacklogItem, "validated", map[string]any{objects.FieldKeyArtifacts: []any{"b.go"}}),
	}}
	cases := []struct {
		name string
		item map[string]any
		want bool
	}{
		{"nil item", nil, false},
		{"no upstream", map[string]any{}, false},
		{"missing upstream", map[string]any{"depends_on": []any{"BLI-GONE"}}, true},
		{"incomplete upstream", map[string]any{"upstream_task_refs": []any{"BLI-OPEN"}}, true},
		{"complete upstream without artifacts", map[string]any{"depends_on": []any{"BLI-NOART"}}, true},
		{"validated upstream with artifacts", map[string]any{"depends_on": []any{"BLI-VALIDATED"}}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, isBlockedByUnverifiedUpstream(ctx, sp, cov85Sec(), tc.item), tc.name)
	}
	assert.False(t, isBlockedByUnverifiedUpstream(ctx, nil, cov85Sec(), map[string]any{"depends_on": []any{"BLI-GONE"}}))
}

func TestCov85ResolveVerifiedUpstreamDeliverables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := &cov85OrchStorage{objs: map[string]map[string]any{
		"BLI-LIST": cov85Obj("BLI-LIST", objects.KindBacklogItem, objects.ObjectStatusComplete, map[string]any{
			objects.FieldKeyTitle:     "List artifacts",
			objects.FieldKeyArtifacts: []any{"pkg/a.go", "pkg/b.go"},
			"result_summary":          "Shipped A and B",
		}),
		"BLI-STR": cov85Obj("BLI-STR", objects.KindBacklogItem, "validated", map[string]any{
			objects.FieldKeyArtifacts: "docs/c.md",
			"summary":                 "Docs only",
		}),
		"BLI-BARE": cov85Obj("BLI-BARE", objects.KindBacklogItem, objects.ObjectStatusComplete, nil),
	}}

	got := resolveVerifiedUpstreamDeliverables(ctx, sp, cov85Sec(), map[string]any{
		"depends_on":         []any{"BLI-GONE", "BLI-LIST"},
		"upstream_task_refs": []any{"BLI-STR", "BLI-BARE"},
	})
	assert.True(t, strings.HasPrefix(got, "## Upstream Verified Deliverables\n"))
	assert.Equal(t, 1, strings.Count(got, "## Upstream Verified Deliverables"))
	assert.Contains(t, got, "- **List artifacts** (`BLI-LIST`, status: `complete`):\n  - Deliverable Artifact: `pkg/a.go`\n  - Deliverable Artifact: `pkg/b.go`\n  - Summary: Shipped A and B\n")
	assert.Contains(t, got, "- **BLI-STR** (`BLI-STR`, status: `validated`):\n  - Deliverable Artifact: `docs/c.md`\n  - Summary: Docs only\n")
	assert.Contains(t, got, "- **BLI-BARE** (`BLI-BARE`, status: `complete`):\n")
	assert.NotContains(t, got, "BLI-GONE")

	assert.Empty(t, resolveVerifiedUpstreamDeliverables(ctx, sp, cov85Sec(), map[string]any{"depends_on": []any{"BLI-GONE"}}))
	assert.Empty(t, resolveVerifiedUpstreamDeliverables(ctx, sp, cov85Sec(), map[string]any{}))
	assert.Empty(t, resolveVerifiedUpstreamDeliverables(ctx, nil, cov85Sec(), map[string]any{"depends_on": []any{"BLI-LIST"}}))
}

func TestCov85ResolveItemPersonaID(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "PER-ASSIGNEE", resolveItemPersonaID(koi.Wrap(map[string]any{
		objects.FieldKeyAssigneePersonaRef: "PER-ASSIGNEE", objects.FieldKeyPersonaRef: "PER-REF",
	})))
	assert.Equal(t, "PER-REF", resolveItemPersonaID(koi.Wrap(map[string]any{objects.FieldKeyPersonaRef: "PER-REF"})))
	assert.Equal(t, "PER-FIRST", resolveItemPersonaID(koi.Wrap(map[string]any{objects.FieldKeyPersonaRefs: []any{"PER-FIRST", "PER-SECOND"}})))
	assert.Empty(t, resolveItemPersonaID(koi.Wrap(map[string]any{})))
}

func cov85StepTitles(steps []map[string]any) []string {
	titles := make([]string, 0, len(steps))
	for _, s := range steps {
		titles = append(titles, koi.GetString(s, objects.FieldKeyTitle))
	}
	return titles
}

func TestCov85BuildOrchestratedTaskSteps(t *testing.T) {
	t.Parallel()
	validation := orchestrationValidation{command: "go test ./pkg/x/", source: validationSourceTestCases, testCaseIDs: []string{"TST-1"}}

	assert.Equal(t, []string{"Implementation Phase", "Kernel Graph Composition Context"},
		cov85StepTitles(buildOrchestratedTaskSteps("PER-TPM", validation)))
	assert.Equal(t, []string{"Implementation Phase"},
		cov85StepTitles(buildOrchestratedTaskSteps("PER-ENGINEER", orchestrationValidation{})))

	steps := buildOrchestratedTaskSteps("PER-SYSTEM-ARCHITECT", validation)
	assert.Equal(t, []string{"Implementation Phase", "Kernel Graph Composition Context", "Validation Phase"}, cov85StepTitles(steps))
	assert.Equal(t, "go test ./pkg/x/", steps[2][objects.FieldKeyCommand])
	assert.Equal(t, "command_exit_code", steps[2]["verification_strategy"])
	assert.Equal(t, "Must pass the bound test case(s) TST-1.", steps[2][objects.FieldKeyDescription])
}

func TestCov85BuildOrchestratedAgentTaskObject(t *testing.T) {
	t.Parallel()
	envelope := &agentprompt.TaskEnvelope{Description: "env", PolicyRefs: []string{"POL-1"}, SkillRefs: []string{"ASK-1"}}
	item := koi.Wrap(map[string]any{objects.FieldKeyModelTier: "tier_1_complex"})

	pipeline := buildOrchestratedAgentTaskObject(&orchestratorState{planID: "PIP-1", isPipeline: true}, item, "BLI-1", "PER-ENG", "Do it", envelope, orchestrationValidation{})
	assert.Equal(t, "PIP-1", pipeline[objects.FieldKeyPipelineRef])
	assert.NotContains(t, pipeline, objects.FieldKeyPriorityPlanRef)
	assert.Equal(t, []string{"POL-1"}, pipeline[objects.FieldKeyPolicyRefs])
	assert.Equal(t, []string{"ASK-1", "BLI-1"}, pipeline[objects.FieldKeyRelatedObjectRefs])
	assert.Equal(t, "tier_1_complex", pipeline[objects.FieldKeyModelTier])
	assert.Equal(t, orchestratedTaskStatus, pipeline[objects.FieldKeyStatus])

	strategic := buildOrchestratedAgentTaskObject(&orchestratorState{planID: "STR-1", isStrategicPlan: true}, koi.Wrap(map[string]any{}), "generated-1", "PER-ENG", "Review", &agentprompt.TaskEnvelope{}, orchestrationValidation{})
	assert.NotContains(t, strategic, objects.FieldKeyPipelineRef)
	assert.NotContains(t, strategic, objects.FieldKeyPriorityPlanRef)
	assert.NotContains(t, strategic, objects.FieldKeyRelatedObjectRefs)
	assert.NotContains(t, strategic, objects.FieldKeyPolicyRefs)
	assert.Equal(t, "standard", strategic[objects.FieldKeyModelTier])
}

func TestCov85RecordOrchestratedAuditEvent(t *testing.T) {
	t.Parallel()
	ok := &cov85OrchStorage{}
	recordOrchestratedAuditEvent(context.Background(), &orchestratorState{sp: ok, secCtx: cov85Sec()}, "prompt_run_start", "Start", map[string]any{"run_id": "R1"})
	require.Len(t, ok.created, 1)
	assert.Equal(t, objects.KindAuditEvent, ok.created[0][objects.FieldKeyKind])
	assert.Equal(t, "prompt_run_start", ok.created[0][objects.FieldKeyEventType])

	failing := &cov85OrchStorage{createErr: errCov85Orch}
	recordOrchestratedAuditEvent(context.Background(), &orchestratorState{sp: failing, secCtx: cov85Sec()}, "prompt_run_error", "Err", nil)
	assert.Empty(t, failing.created)
}

type cov85BrokenWriter struct{ calls int }

func (w *cov85BrokenWriter) Write([]byte) (int, error) {
	w.calls++
	return 0, errCov85Orch
}

func TestCov85WriteOrchestrateStatusMessage(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	okCmd := &cobra.Command{Use: "orchestrate"}
	okCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	writeOrchestrateStatusMessage(context.Background(), &orchestratorState{cmd: okCmd}, "hello\n")
	assert.Equal(t, "hello\n", buf.String())

	broken := &cov85BrokenWriter{}
	badCmd := &cobra.Command{Use: "orchestrate"}
	badCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), broken))
	writeOrchestrateStatusMessage(context.Background(), &orchestratorState{cmd: badCmd}, "lost\n")
	assert.Equal(t, 1, broken.calls)

	var out orchestrateCommandOutput
	assert.True(t, out.humanFormat(nil))
}

func TestCov85ExtractOrchestratedItemMeta(t *testing.T) {
	t.Parallel()
	state := &orchestratorState{personaRole: "coder-agent"}
	meta := extractOrchestratedItemMeta(state, map[string]any{
		objects.FieldKeyTitle: "Item", objects.FieldKeyCapabilityType: "gpu", "sub_agent": "gemini-cli",
	})
	assert.Equal(t, "Item", meta.title)
	assert.Equal(t, "gpu", meta.capability)
	assert.Equal(t, "gemini-cli", meta.subAgent)
	assert.Equal(t, "coder-agent", extractOrchestratedItemMeta(state, map[string]any{}).subAgent)
}
