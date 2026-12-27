package agentprompt

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type plan326StorageCtx = pkgctx.StorageContext

type plan326MemStore struct {
	storage.NoopObjectStorage
	objs        map[string]map[string]any
	listByKind  map[string][]map[string]any
	listErrKind map[string]error
	createErr   error
	existsFalse bool
	nilReadID   string
}

func (s *plan326MemStore) Exists(_ context.Context, _ *pkgctx.SecurityContext, id string) (bool, error) {
	if s.existsFalse {
		return false, nil
	}
	_, ok := s.objs[id]
	return ok, nil
}

func (s *plan326MemStore) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.nilReadID != "" && id == s.nilReadID {
		return nil, nil
	}
	if obj, ok := s.objs[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *plan326MemStore) List(_ context.Context, _ *pkgctx.SecurityContext, _ *plan326StorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if err := s.listErrKind[filter.Kind]; err != nil {
		return nil, err
	}
	return &storage.QueryResult{Objects: s.listByKind[filter.Kind]}, nil
}

func (s *plan326MemStore) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return s.createErr
}

func (s *plan326MemStore) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, obj map[string]any) error {
	if s.objs == nil {
		s.objs = map[string]map[string]any{}
	}
	s.objs[id] = obj
	return nil
}

func plan326ParallelCtx(t *testing.T) (context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	t.Parallel()
	return context.Background(), pkgctx.NewSystemSecurityContext()
}

func TestPlan326_TaskEnvelopeAndStandingBoundaries(t *testing.T) {
	ctx, sec := plan326ParallelCtx(t)

	env, err := BuildTaskEnvelope(ctx, nil, sec, t.TempDir(), TaskPromptOptions{
		PlanTitle:            "Plan 326",
		PlanID:               "PRI-326",
		SessionID:            "SES-326",
		TargetAgent:          "PER-CRAFTSMAN",
		Capability:           "go",
		TaskTitle:            "Lift coverage",
		TaskContext:          "Context body",
		UpstreamDeliverables: "Upstream artifact summary",
	})
	require.NoError(t, err)
	assert.Contains(t, env.Description, "Session: SES-326")
	assert.Contains(t, env.Description, "Context body")
	assert.Contains(t, env.Description, "Upstream artifact summary")
	assert.NotEmpty(t, env.PolicyRefs)

	readFallbackStore := &plan326MemStore{
		existsFalse: true,
		objs: map[string]map[string]any{
			"POL-READ-ONLY-EXISTS": {objects.FieldKeyID: "POL-READ-ONLY-EXISTS"},
		},
	}
	assert.True(t, policyExistsInStorage(ctx, readFallbackStore, sec, "POL-READ-ONLY-EXISTS"))

	assert.Equal(t, []string{"A", "B"}, objectIDs([]map[string]any{
		{objects.FieldKeyID: ""},
		{objects.FieldKeyID: "A"},
		{objects.FieldKeyID: "A"},
		{objects.FieldKeyID: "B"},
	}))
	assert.Equal(t, []string{"X", "Y"}, uniqueIDs([]string{" ", "X"}, []string{"", "X", "Y"}))

	errStore := &plan326MemStore{
		listErrKind: map[string]error{objects.KindPolicy: errors.New("policy list boom")},
	}
	assert.Nil(t, DiscoverStandingPolicies(ctx, errStore, sec))
	id, title := ResolvePolicyByIntent(ctx, errStore, sec, "testing", "TDD")
	assert.Empty(t, id)
	assert.Empty(t, title)

	blankIDStore := &plan326MemStore{
		listByKind: map[string][]map[string]any{
			objects.KindPolicy: {
				{objects.FieldKeyID: "", objects.FieldKeyCategory: "testing", objects.FieldKeyTitle: "TDD"},
				{objects.FieldKeyID: "POL-1", objects.FieldKeyCategory: "other", objects.FieldKeyTitle: "TDD Fallback"},
			},
		},
	}
	id, title = ResolvePolicyByIntent(ctx, blankIDStore, sec, "testing", "TDD")
	assert.Equal(t, "POL-1", id)
	assert.Equal(t, "TDD Fallback", title)
}

func TestPlan326_ContextScopeWorkClassTemplateAndSteps(t *testing.T) {
	ctx, sec := plan326ParallelCtx(t)

	assert.NoError(t, ValidateContextScope(""))
	h1 := ComputeContextHash(ContextHashInput{PolicyIDs: []string{"", " ", "POL-1", "POL-1"}})
	h2 := ComputeContextHash(ContextHashInput{PolicyIDs: []string{"POL-1"}})
	assert.Equal(t, h1, h2)

	root := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/demo\n"), paths.FilePerm644))
	archDir := filepath.Join(root, "docs", "architecture")
	require.NoError(t, fileutil.MkdirAll(archDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "ignore.txt"), []byte("txt"), paths.FilePerm644))
	for i := 0; i < 10; i++ {
		require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, fmt.Sprintf("ADR_%02d.md", i)), []byte("# ADR"), paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, fmt.Sprintf("design_%02d.md", i)), []byte("# Design"), paths.FilePerm644))
	}

	planBroad := BuildBaseStandardsSection(ContextScopeBroad, WorkClassPlanning, root)
	assert.Contains(t, planBroad, "Architecture Decision Records")
	assert.Contains(t, planBroad, "docs/architecture/ADR_00.md")
	assert.Contains(t, planBroad, "docs/architecture/design_00.md")
	assert.NotContains(t, planBroad, "ignore.txt")

	goStd := BuildBaseStandardsSection(ContextScopeStandard, WorkClassCoding, root)
	assert.Contains(t, goStd, "go test -race ./...")

	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "cmd", "zqk-vet"), paths.DirPerm755))
	roZQK := BuildBaseStandardsSection(ContextScopeStandard, WorkClassReadOnly, root)
	assert.Contains(t, roZQK, "alloc_size_overflow")

	assert.Nil(t, discoverArchitectureDocs("", 10))
	assert.Nil(t, discoverArchitectureDocs(t.TempDir(), 10))

	assert.True(t, IsPersonaProcessAdmin("PER-X", map[string]any{"work_class": "process_admin"}))
	assert.False(t, IsPersonaProcessAdmin("PER-TPM", map[string]any{"work_class": "coding"}))
	ro, decided := classifyPersonaCapabilities([]string{})
	assert.False(t, ro)
	assert.False(t, decided)
	ro, decided = classifyPersonaCapabilities([]string{"other_cap"})
	assert.False(t, ro)
	assert.False(t, decided)

	tplStore := &plan326MemStore{
		nilReadID: "PROMPT-NIL",
		objs: map[string]map[string]any{
			"PROMPT-UNSET": {
				objects.FieldKeyKind:       objects.KindPromptTemplate,
				objects.FieldKeyPromptBody: "body",
			},
		},
	}
	_, _, err := LoadActivePromptTemplate(ctx, tplStore, sec, "PROMPT-NIL")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
	_, _, err = LoadActivePromptTemplate(ctx, tplStore, sec, "PROMPT-UNSET")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status=unset")

	noKW := FormatTaskStepsPromptSectionWithConstraints(nil, WorkClassPlanning, HostGeneric, root, SeatConstraints{NoKernelWrites: true})
	assert.Contains(t, noKW, "No Kernel Writes")
	planSteps := FormatTaskStepsPromptSectionWithConstraints(nil, WorkClassPlanning, HostGeneric, root, SeatConstraints{})
	assert.Contains(t, planSteps, "Planning & Design Execution")
	docSteps := FormatTaskStepsPromptSectionWithConstraints([]map[string]any{{objects.FieldKeyTitle: "Draft doc"}}, WorkClassDocsEval, HostGeneric, root, SeatConstraints{})
	assert.Contains(t, docSteps, "Execute the following steps in order:")
}

func TestPlan326_PolicyBoundaries(t *testing.T) {
	t.Parallel()
	sec := pkgctx.NewSystemSecurityContext()

	store := &plan326MemStore{
		objs: map[string]map[string]any{
			"PER-TEST": {
				objects.FieldKeyID:                    "PER-TEST",
				objects.FieldKeyInteractionPolicyRefs: []any{"POL-MISSING", "POL-OK"},
			},
			"POL-OK": {
				objects.FieldKeyID:    "POL-OK",
				objects.FieldKeyTitle: "",
			},
		},
	}

	var nilCtx context.Context
	gotCtx, ok := preparePolicyContext(nilCtx, store)
	assert.True(t, ok)
	assert.NotNil(t, gotCtx)

	bound, err := LoadBoundPolicies(context.Background(), store, sec, "PER-TEST")
	require.NoError(t, err)
	require.Len(t, bound.ActivePolicies, 1)
	assert.Contains(t, bound.GeneratePromptSectionRefs(), "Unnamed Policy")
	assert.Contains(t, bound.GeneratePromptSectionBodies(), "Unnamed Policy")

	var nilPol *PolicyEnforcement
	assert.Nil(t, nilPol.FilterForWorkClass(WorkClassCoding))
	assert.False(t, isTPMOnlyPolicy(nil))
	assert.False(t, isCodingMutationPolicy(nil))
	assert.True(t, isCodingMutationPolicy(map[string]any{objects.FieldKeyID: "POL-GIT-001"}))
	assert.True(t, isCodingMutationPolicy(map[string]any{objects.FieldKeyID: "POL-CAT", objects.FieldKeyCategory: "testing"}))

	mixed := &PolicyEnforcement{
		ActivePolicies: []map[string]any{
			{objects.FieldKeyID: "POL-TPM-KW", objects.FieldKeyTitle: "Enforce groom-ahead cadence"},
			{objects.FieldKeyID: "POL-KEEP", objects.FieldKeyTitle: "General Safety"},
		},
	}
	filtered := mixed.FilterForWorkClass(WorkClassCoding)
	require.Len(t, filtered.ActivePolicies, 1)
	assert.Equal(t, "POL-KEEP", filtered.ActivePolicies[0][objects.FieldKeyID])

	merged := mergePolicyEnforcements(nil, &PolicyEnforcement{
		ActivePolicies: []map[string]any{nil, {objects.FieldKeyID: "POL-1"}},
	})
	require.Len(t, merged.ActivePolicies, 1)
}

func TestPlan326_SkillsBoundaries(t *testing.T) {
	ctx, sec := plan326ParallelCtx(t)

	// SyncASKTwins error branches: ReadDir non-NotExist, List error, existing title + Create error.
	rootBlocked := t.TempDir()
	zqkDir := filepath.Join(rootBlocked, paths.ProjectDataDir)
	require.NoError(t, fileutil.MkdirAll(zqkDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(zqkDir, paths.SkillsSubdir), []byte("not-a-dir"), paths.FilePerm644))
	require.Error(t, SyncASKTwins(ctx, &plan326MemStore{}, sec, rootBlocked))

	rootSkills := t.TempDir()
	skillsDir := filepath.Join(rootSkills, paths.ProjectDataDir, paths.SkillsSubdir)
	require.NoError(t, fileutil.MkdirAll(skillsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillsDir, "existing.skill"), []byte("x"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillsDir, "fresh.skill"), []byte("x"), paths.FilePerm644))

	listFail := &plan326MemStore{listErrKind: map[string]error{objects.KindAgentSkill: errors.New("list fail")}}
	require.Error(t, SyncASKTwins(ctx, listFail, sec, rootSkills))
	_, err := LoadRelevantSkillsOpts(ctx, listFail, sec, SkillLoadOptions{TaskDescription: "fresh"})
	require.Error(t, err)

	createFail := &plan326MemStore{
		listByKind: map[string][]map[string]any{
			objects.KindAgentSkill: {{objects.FieldKeyTitle: "existing"}},
		},
		createErr: errors.New("create fail"),
	}
	require.Error(t, SyncASKTwins(ctx, createFail, sec, rootSkills))

	nilEnf, err := LoadRelevantSkillsOpts(ctx, nil, sec, SkillLoadOptions{})
	require.NoError(t, err)
	assert.Empty(t, nilEnf.RelevantSkills)

	// verifySkillForPrompt + classifyRelevantSkills + persistBootASKRefsToPersona
	seen := map[string]struct{}{}
	okAdd, err := verifySkillForPrompt(map[string]any{}, rootSkills, seen)
	require.NoError(t, err)
	assert.False(t, okAdd)
	okAdd, err = verifySkillForPrompt(map[string]any{objects.FieldKeyID: "ASK-ARCH", objects.FieldKeyStatus: objects.ObjectStatusArchived}, rootSkills, seen)
	require.NoError(t, err)
	assert.False(t, okAdd)
	seen["ASK-DUP"] = struct{}{}
	okAdd, err = verifySkillForPrompt(map[string]any{objects.FieldKeyID: "ASK-DUP"}, rootSkills, seen)
	require.NoError(t, err)
	assert.False(t, okAdd)

	badSkill := map[string]any{
		objects.FieldKeyID:                  "ASK-BAD",
		objects.FieldKeyFilePath:            "missing-skill-dir",
		objects.FieldKeyInstructionsSummary: orchestrationBootMarker,
	}
	_, _, _, _, _, err = classifyRelevantSkills([]map[string]any{badSkill}, rootSkills, map[string]struct{}{"ASK-BAD": {}}, "")
	require.Error(t, err)
	_, _, _, _, _, err = classifyRelevantSkills([]map[string]any{badSkill}, rootSkills, map[string]struct{}{}, "")
	require.Error(t, err)

	persistStore := &plan326MemStore{
		objs: map[string]map[string]any{
			"PER-ANY": {objects.FieldKeyRelatedObjectRefs: []any{"ASK-OLD"}},
		},
	}
	persistBootASKRefsToPersona(ctx, persistStore, sec, "PER-MISSING", []string{"ASK-NEW"})
	persistBootASKRefsToPersona(ctx, persistStore, sec, "PER-ANY", []string{"ASK-NEW"})
	assert.Len(t, persistStore.objs["PER-ANY"][objects.FieldKeyRelatedObjectRefs].([]any), 2)

	plainFile := filepath.Join(rootSkills, "skillfile.txt")
	require.NoError(t, fileutil.WriteFile(plainFile, []byte("plain"), paths.FilePerm644))
	resolved, err := resolveSkillMarkdownPathSafe(rootSkills, "skillfile.txt")
	require.NoError(t, err)
	assert.Equal(t, plainFile, resolved)
}

func TestPlan326_SkillsFormattingAndTruncate(t *testing.T) {
	t.Parallel()

	var nilSkills *SkillEnforcement
	assert.Nil(t, nilSkills.FilterForWorkClass(WorkClassCoding))
	assert.Contains(t, nilSkills.GeneratePromptSectionWithLinkedBodies(0), "No specialized skills")

	assert.False(t, isCodeEditingSkill(nil))
	assert.True(t, isCodeEditingSkill(map[string]any{objects.FieldKeyTitle: "Senior Code Craftsman"}))
	assert.False(t, isMutationOrientedSkill(nil))
	assert.True(t, isMutationOrientedSkill(map[string]any{objects.FieldKeyDescription: "Handles object steward tasks"}))

	se := &SkillEnforcement{
		LinkedSkillIDs: map[string]bool{"ASK-LINKED": true},
		RelevantSkills: []map[string]any{
			{
				objects.FieldKeyID:                  "ASK-LINKED",
				objects.FieldKeyTitle:               "Linked No Instr",
				objects.FieldKeyInstructionsSummary: "Linked summary",
				"slug":                              "custom-slug",
			},
			{
				objects.FieldKeyID:                  "ASK-OTHER",
				objects.FieldKeyTitle:               "Other Skill",
				objects.FieldKeyInstructionsSummary: "Other summary",
			},
		},
	}
	rendered := se.GeneratePromptSectionWithLinkedBodies(0)
	assert.Contains(t, rendered, "[Linked Skill]")
	assert.Contains(t, rendered, "custom-slug/SKILL.md")
	assert.Contains(t, rendered, "`ASK-OTHER` — Other Skill")
	assert.Contains(t, rendered, "Other summary")

	assert.Empty(t, resolveSkillPackDisplayPath(nil))
	assert.Empty(t, resolveSkillPackDisplayPath(map[string]any{}))
	assert.Contains(t, resolveSkillPackDisplayPath(map[string]any{objects.FieldKeyTitle: "Title Derived"}), "title-derived/SKILL.md")

	// Multi-byte UTF-8: byte length > 4, rune length == 3 <= 4.
	assert.Equal(t, "日本語", promptBudgetTruncation.Apply("日本語", 4))
}

func TestPlan326_BuilderObserverAndHostBoundaries(t *testing.T) {
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	store := &plan326MemStore{
		objs: map[string]map[string]any{
			OnboardingPromptTemplateID: {objects.FieldKeyID: OnboardingPromptTemplateID, objects.FieldKeyPromptBody: ""},
			SentinelPromptTemplateID:   {objects.FieldKeyID: SentinelPromptTemplateID, objects.FieldKeyPromptBody: ""},
		},
		listByKind: map[string][]map[string]any{
			objects.KindPolicy: {{objects.FieldKeyID: "P", objects.FieldKeyTitle: "", objects.FieldKeyDescription: ""}},
		},
	}
	onboard, err := BuildOnboardingPrompt(ctx, store, 4096)
	require.NoError(t, err)
	assert.Contains(t, onboard, "Initialize agent session.")

	sentinel, err := BuildSentinelPrompt(ctx, store, sec, "", SentinelPromptOptions{StateJSON: `{}`})
	require.NoError(t, err)
	assert.Contains(t, sentinel, "CAP Kernel Steward")

	// Claude Code host completion framing across constraints & work classes + ReadOnly + ContextHash + Routing + StrictTokenBudget.
	root := t.TempDir()
	for _, tc := range []struct {
		name string
		opts TaskPromptOptions
		want string
	}{
		{
			name: "readonly_constraint",
			opts: TaskPromptOptions{
				Host: HostClaudeCode, Constraints: SeatConstraints{ReadOnly: true},
				ContextHash: "deadbeef1234", RecommendedTier: "fast", RecommendedModel: "haiku",
				StrictTokenBudget: true, TokenBudget: 4000,
			},
			want: "read-only verification",
		},
		{
			name: "no_kernel_writes",
			opts: TaskPromptOptions{Host: HostClaudeCode, Constraints: SeatConstraints{NoKernelWrites: true}, WorkClass: WorkClassPlanning},
			want: "Do NOT create, update, link, or promote Knowledge Kernel objects",
		},
		{
			name: "process_admin",
			opts: TaskPromptOptions{Host: HostClaudeCode, WorkClass: WorkClassProcessAdmin},
			want: "delegate code mutations to peer craftsmen",
		},
		{
			name: "docs_eval",
			opts: TaskPromptOptions{Host: HostClaudeCode, WorkClass: WorkClassDocsEval},
			want: "document or evaluation task",
		},
	} {
		prompt, _, _, bErr := BuildTaskPromptWithStats(ctx, store, sec, root, tc.opts)
		require.NoError(t, bErr, tc.name)
		assert.Contains(t, prompt, tc.want, tc.name)
	}

	// Skill seal error propagation in Execute and Persist layers.
	badSkillStore := &plan326MemStore{
		listByKind: map[string][]map[string]any{
			objects.KindAgentSkill: {{
				objects.FieldKeyID:                  "ASK-SEAL-FAIL",
				objects.FieldKeyFilePath:            "missing-skill.md",
				objects.FieldKeyInstructionsSummary: orchestrationBootMarker,
			}},
		},
	}
	_, _, _, err = BuildTaskPromptWithStats(ctx, badSkillStore, sec, root, TaskPromptOptions{TaskTitle: "seal fail"})
	require.Error(t, err)
	_, _, _, err = BuildTaskPromptWithStats(ctx, badSkillStore, sec, root, TaskPromptOptions{Layer: PromptLayerPersist, TaskTitle: "seal fail"})
	require.Error(t, err)

	// Nil ctx in RelevantObserverSection + host env detection false path.
	var nilCtx context.Context
	obs := RelevantObserverSection(nilCtx, root, "symbol", "extra")
	assert.True(t, strings.Contains(obs, "Codebase Structural Context"))

	t.Setenv("ZQK_TEST_ALLOW_HOST_ENV", "1")
	t.Setenv("CLAUDECODE", "")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	assert.False(t, isClaudeCodeEnv())
}
