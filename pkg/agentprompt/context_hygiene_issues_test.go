package agentprompt

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestIssue2757_PlannerAndWriterPersonasOmitCodeBriefAndListLinkedSkillsFirst(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "agentprompt_2757",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := context.Background()

	// Seed a planning persona with linked skills.
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PER-PLANNER-01",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "Roadmap Planner",
		objects.FieldKeyRole:          "planner",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: "2.0.0",
		"agent_skill_refs":            []any{"ASK-PLAN-METHOD"},
	}))
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                  "ASK-PLAN-METHOD",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "Planning Methodology",
		objects.FieldKeyStatus:              objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion:       "2.0.0",
		objects.FieldKeyInstructionsSummary: "Decompose milestones into verifiable deliverables.",
		objects.FieldKeyInstructions:        "PLANNING BODY: Always verify dependency graphs before finalizing milestone dates.",
	}))
	// Seed an unrelated implementation boot skill that would otherwise appear ahead of linked skills.
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                  "ASK-AAA-CODE-CRAFTSMAN",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "Code Craftsman",
		objects.FieldKeyStatus:              objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion:       "2.0.0",
		objects.FieldKeyInstructionsSummary: "[orchestration-boot] TDD, idiomatic implementation, and clean PRs.",
	}))

	// Seed 15 active policies (including coding and TPM-only ones) to test policy filtering + capping.
	for i := 1; i <= 15; i++ {
		require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:            fmt.Sprintf("POL-GEN-%03d", i),
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         fmt.Sprintf("General Governance Policy %d", i),
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: "2.0.0",
		}))
	}
	require.NoError(t, fs.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "POL-AGENT-TPM-GROOM-AHEAD-001",
		objects.FieldKeyKind:          objects.KindPolicy,
		objects.FieldKeyTitle:         "TPM Groom-Ahead Policy",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: "2.0.0",
	}))

	// Verify persona classification.
	plannerObj, err := fs.Read(ctx, secCtx, "PER-PLANNER-01")
	require.NoError(t, err)
	assert.Equal(t, WorkClassPlanning, ClassifyPersonaWorkClass("PER-PLANNER-01", plannerObj))
	assert.Equal(t, WorkClassDocsEval, ClassifyPersonaWorkClass("technical_writer", nil))
	assert.Equal(t, WorkClassReadOnly, ClassifyPersonaWorkClass("code_reviewer", nil))

	prompt, sizeReport, attrs, err := BuildTaskPromptWithStats(ctx, fs, secCtx, root, TaskPromptOptions{
		TaskTitle:   "Do the task in TASK.md",
		PersonaID:   "PER-PLANNER-01",
		TargetAgent: "PER-PLANNER-01",
		Host:        HostClaudeCode,
		WorkClass:   WorkClassPlanning,
		IncludeTDD:  true,
		Scope:       ContextScopeStandard,
	})
	require.NoError(t, err)

	// 1. Code-only sections omitted.
	assert.NotContains(t, prompt, "Mandatory Execution Steps (Mutation Evidence Required)")
	assert.NotContains(t, prompt, "Coding Standards & Architecture Base Layer")
	assert.NotContains(t, prompt, "pkg/scheduler/")
	assert.NotContains(t, prompt, "zqk-vet")
	assert.NotContains(t, prompt, "- TDD:")

	// 2. Linked skill appears and unrelated code-craftsman skill is filtered out.
	assert.Contains(t, prompt, "ASK-PLAN-METHOD")
	assert.NotContains(t, prompt, "ASK-AAA-CODE-CRAFTSMAN")

	// 3. Linked skill instructions body delivered (#2723).
	assert.Contains(t, prompt, "PLANNING BODY: Always verify dependency graphs before finalizing milestone dates.")
	assert.Contains(t, prompt, ".zqk/skills/plan-method/SKILL.md")
	assert.Contains(t, prompt, "object get ASK-PLAN-METHOD --format yaml")

	// 4. Policy list filtered (no TPM-only policies) and capped with omitted count + pointer.
	assert.NotContains(t, prompt, "POL-AGENT-TPM-GROOM-AHEAD-001")
	assert.Contains(t, prompt, "additional active project policy/policies omitted for scope")

	// 5. Context size report and attributions populated.
	assert.Greater(t, sizeReport.TotalChars, 0)
	assert.Equal(t, len(prompt), sizeReport.TotalChars)
	assert.NotEmpty(t, sizeReport.Parts)
	assert.NotEmpty(t, attrs)
}

func TestIssue2723_GeneratePromptSectionRefsIncludesPackPathAndFetchCommand(t *testing.T) {
	t.Parallel()

	se := &SkillEnforcement{
		RelevantSkills: []map[string]any{
			{
				objects.FieldKeyID:                  "ASK-COMMUNITY-QA-VERIFICATION",
				objects.FieldKeyTitle:               "QA Verification",
				objects.FieldKeyInstructionsSummary: "Verify requirement criteria.",
			},
		},
	}
	section := se.GeneratePromptSectionRefs()
	assert.Contains(t, section, "path: `.zqk/skills/qa-verification/SKILL.md`")
	assert.Contains(t, section, "fetch: `")
	assert.Contains(t, section, "object get ASK-COMMUNITY-QA-VERIFICATION --format yaml`")
}

func TestIssue2718_SeatConstraintsAndPrecedenceSuppressTPMKernelWrites(t *testing.T) {
	t.Parallel()

	brief := "Review the draft plan and propose a regroom. You must not create, update or promote kernel objects; the parent session is the only kernel writer. Return a proposal."
	detected := DetectBriefConstraints(brief)
	assert.True(t, detected.NoKernelWrites)
	assert.False(t, detected.ReadOnly)

	structured := ParseSeatConstraints([]string{"no_kernel_writes", "no_external_writes"})
	assert.True(t, structured.NoKernelWrites)
	assert.True(t, structured.NoExternalWrites)

	steps := FormatTaskStepsPromptSectionWithConstraints(nil, WorkClassProcessAdmin, HostClaudeCode, "", structured)
	assert.NotContains(t, steps, "You ARE authorized and expected to mint")
	assert.Contains(t, steps, "no_kernel_writes")
	assert.Contains(t, steps, "do NOT create, update, link, or promote Knowledge Kernel objects")

	prec := BuildPrecedenceSection(structured)
	assert.Contains(t, prec, "## Context Precedence")
	assert.Contains(t, prec, "Explicit restrictions and constraints in the parent's brief take precedence")
	assert.Contains(t, prec, "no_kernel_writes")
	assert.Contains(t, prec, "no_external_writes")
}
