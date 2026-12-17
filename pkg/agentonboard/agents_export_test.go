package agentonboard

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/router"
	"github.com/zqk-os/zqk/pkg/storage/wal"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedTestProcessPersonasAndSkills(t *testing.T, root string) {
	t.Helper()
	personaDir := filepath.Join(root, paths.ProjectDataDir, "process", "persona")
	skillDir := filepath.Join(root, paths.ProjectDataDir, "process", "agent_skill")
	require.NoError(t, fileutil.EnsureDir(personaDir))
	require.NoError(t, fileutil.EnsureDir(skillDir))

	personas := map[string]string{
		"PER-COMMUNITY-SOFTWARE-ENGINEER.yaml": `kind: persona
schema_version: "2.0.0"
id: PER-COMMUNITY-SOFTWARE-ENGINEER
title: Software Engineer
role: software_engineer
status: approved
description: |
  Core software engineering persona for implementing features and deterministic TDD unit tests.
needs:
  - Strict Test-Driven Development (TDD)
  - Zero linter warnings on all commits
agent_skill_refs:
  - ASK-COMMUNITY-CODE-CRAFTSMAN
`,
		"PER-COMMUNITY-TPM.yaml": `kind: persona
schema_version: "2.0.0"
id: PER-COMMUNITY-TPM
title: Technical Program Manager
role: technical_program_manager
status: approved
description: |
  Technical program management persona responsible for backlog triage and roadmap alignment.
needs:
  - Backlog hygiene and priority tiering
agent_skill_refs:
  - ASK-COMMUNITY-OBJECT-STEWARD
`,
		"PER-COMMUNITY-SYSTEM-ARCHITECT.yaml": `kind: persona
schema_version: "2.0.0"
id: PER-COMMUNITY-SYSTEM-ARCHITECT
title: System Architect
role: system_architect
status: approved
description: |
  System architecture persona responsible for package boundary enforcement and ADR governance.
needs:
  - Strict layering model enforcement
agent_skill_refs:
  - ASK-COMMUNITY-ARCH-DESIGN
`,
		"PER-COMMUNITY-QA-AUDITOR.yaml": `kind: persona
schema_version: "2.0.0"
id: PER-COMMUNITY-QA-AUDITOR
title: QA Auditor
role: qa_auditor
status: approved
description: |
  Quality assurance persona responsible for testing gates and requirements traceability.
needs:
  - Full requirements-to-criteria traceability
agent_skill_refs:
  - ASK-COMMUNITY-QA-VERIFICATION
`,
		"PER-DRAFT-IGNORED.yaml": `kind: persona
schema_version: "2.0.0"
id: PER-DRAFT-IGNORED
title: Draft Persona
role: draft_role
status: draft
description: Should not be exported while in draft status.
`,
	}
	for name, body := range personas {
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(personaDir, name), []byte(body)))
	}

	skills := map[string]string{
		"ASK-COMMUNITY-CODE-CRAFTSMAN.yaml": `kind: agent_skill
schema_version: "2.0.0"
id: ASK-COMMUNITY-CODE-CRAFTSMAN
title: Software Engineering and Code Craftsmanship
status: approved
instructions_summary: TDD workflow, idiomatic implementation, resource hygiene, and clean PR preparation.
`,
		"ASK-COMMUNITY-OBJECT-STEWARD.yaml": `kind: agent_skill
schema_version: "2.0.0"
id: ASK-COMMUNITY-OBJECT-STEWARD
title: Kernel Object Steward
status: approved
instructions_summary: Manage kernel objects via CLI only; never hand-edit process YAML.
`,
		"ASK-COMMUNITY-ARCH-DESIGN.yaml": `kind: agent_skill
schema_version: "2.0.0"
id: ASK-COMMUNITY-ARCH-DESIGN
title: Architectural Design
status: approved
instructions_summary: Enforce clean package boundaries and ADR discipline.
`,
		"ASK-COMMUNITY-QA-VERIFICATION.yaml": `kind: agent_skill
schema_version: "2.0.0"
id: ASK-COMMUNITY-QA-VERIFICATION
title: QA Verification
status: approved
instructions_summary: Verify requirement criteria and fail-closed test gates.
`,
	}
	for name, body := range skills {
		require.NoError(t, fileutil.WriteSecureFile(filepath.Join(skillDir, name), []byte(body)))
	}
}

func TestExportHostAgents_ClaudeCodeFrontmatterToolsAndSkills(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedTestProcessPersonasAndSkills(t, root)
	exe := brand.ExecutableName()

	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Equal(t, 4, res.PersonaCount, "draft persona must be excluded")
	assert.Len(t, res.Written, 4)
	assert.Empty(t, res.Skipped)
	assert.Empty(t, res.Warnings)

	// Engineer gets full edit tools + hydrated skill summary + boot step + freshness marker
	engPath := filepath.Join(root, ".claude", "agents", exe+"-engineer.md")
	engBytes, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	eng := string(engBytes)
	assert.Contains(t, eng, "name: "+exe+"-engineer\n")
	assert.Contains(t, eng, "PER-COMMUNITY-SOFTWARE-ENGINEER")
	assert.Contains(t, eng, "tools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash\n")
	assert.Contains(t, eng, "model: inherit\n")
	assert.NotContains(t, eng, "model: sonnet\n")
	assert.NotContains(t, eng, "model: opus\n")
	assert.NotContains(t, eng, "model: haiku\n")
	assert.Contains(t, eng, "ASK-COMMUNITY-CODE-CRAFTSMAN")
	assert.Contains(t, eng, "TDD workflow, idiomatic implementation, resource hygiene, and clean PR preparation.")
	assert.Contains(t, eng, "Load each linked skill in full before starting work")
	assert.Contains(t, eng, "Pack: `.zqk/skills/code-craftsman/SKILL.md`")
	assert.Contains(t, eng, "Fetch: `"+exe+" object get ASK-COMMUNITY-CODE-CRAFTSMAN --format yaml`")
	assert.Contains(t, eng, "./bin/"+exe+" agent prepare-context <TASK_ID> --persona-ref PER-COMMUNITY-SOFTWARE-ENGINEER --host claude_code")
	assert.Contains(t, eng, "Host Execution Contract (Human-in-the-Loop)")
	assert.NotContains(t, eng, "NEVER yield control")
	assert.Contains(t, eng, "<!-- "+exe+"-generated: sha256=")

	// TPM, Architect, QA get read-only tools and model: inherit (zero pinned concrete models)
	for _, tc := range []struct {
		slug      string
		personaID string
		skillHint string
	}{
		{exe + "-tpm", "PER-COMMUNITY-TPM", "Manage kernel objects via CLI only"},
		{exe + "-architect", "PER-COMMUNITY-SYSTEM-ARCHITECT", "Enforce clean package boundaries"},
		{exe + "-qa", "PER-COMMUNITY-QA-AUDITOR", "Verify requirement criteria"},
	} {
		raw, rerr := fileutil.ReadFile(filepath.Join(root, ".claude", "agents", tc.slug+".md"))
		require.NoError(t, rerr, "expected %s.md to exist", tc.slug)
		body := string(raw)
		assert.Contains(t, body, "name: "+tc.slug+"\n")
		assert.Contains(t, body, tc.personaID)
		assert.Contains(t, body, "tools: Read, Grep, Glob, Bash\n", "expected read-only tools for %s", tc.slug)
		assert.Contains(t, body, "model: inherit\n", "expected model: inherit for %s", tc.slug)
		assert.NotContains(t, body, "model: opus\n", "must not pin opus for %s", tc.slug)
		assert.NotContains(t, body, "model: sonnet\n", "must not pin sonnet for %s", tc.slug)
		assert.NotContains(t, body, "model: haiku\n", "must not pin haiku for %s", tc.slug)
		assert.Contains(t, body, tc.skillHint)
	}

	// Second run with no changes skips everything cleanly
	res2, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)
	assert.Empty(t, res2.Written)
	assert.Len(t, res2.Skipped, 4)
	assert.Empty(t, res2.Warnings)
}

func TestExportHostAgents_AutoRefreshAndHandEditPreservation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedTestProcessPersonasAndSkills(t, root)
	exe := brand.ExecutableName()

	// Initial export
	_, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)

	// 1. Update TPM persona on disk (unmodified generated file must auto-refresh)
	tpmYAMLPath := filepath.Join(root, paths.ProjectDataDir, "process", "persona", "PER-COMMUNITY-TPM.yaml")
	updatedTPM := `kind: persona
schema_version: "2.0.0"
id: PER-COMMUNITY-TPM
title: Technical Program Manager
role: technical_program_manager
status: approved
description: |
  Updated TPM persona description with milestone coordination focus.
needs:
  - Updated milestone coordination
agent_skill_refs:
  - ASK-COMMUNITY-OBJECT-STEWARD
`
	require.NoError(t, fileutil.WriteSecureFile(tpmYAMLPath, []byte(updatedTPM)))

	// 2. Hand-edit the generated engineer agent file (must be preserved with warning)
	engPath := filepath.Join(root, ".claude", "agents", exe+"-engineer.md")
	engOrig, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	customEdit := strings.Replace(string(engOrig), "## Boot Step", "## Custom Operator Note\nKeep this!\n\n## Boot Step", 1)
	require.NoError(t, fileutil.WriteSecureFile(engPath, []byte(customEdit)))

	// Re-export without --force
	res, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
	})
	require.NoError(t, err)

	// TPM should have been auto-refreshed
	assert.Contains(t, res.Written, ".claude/agents/"+exe+"-tpm.md")
	tpmOut, err := fileutil.ReadFile(filepath.Join(root, ".claude", "agents", exe+"-tpm.md"))
	require.NoError(t, err)
	assert.Contains(t, string(tpmOut), "Updated milestone coordination")

	// Engineer should have been skipped and preserved with a warning
	assert.Contains(t, res.Skipped, ".claude/agents/"+exe+"-engineer.md")
	require.NotEmpty(t, res.Warnings)
	assert.Contains(t, strings.Join(res.Warnings, "\n"), "has local edits")
	engAfter, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	assert.Contains(t, string(engAfter), "Custom Operator Note")

	// Re-export with --force overwrites the hand-edited file
	resForce, err := ExportHostAgents(context.Background(), ExportAgentsOptions{
		ProjectRoot: root,
		Vendor:      VendorClaudeCode,
		Force:       true,
	})
	require.NoError(t, err)
	assert.Contains(t, resForce.Written, ".claude/agents/"+exe+"-engineer.md")
	engForced, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	assert.NotContains(t, string(engForced), "Custom Operator Note")
}

func TestRun_ClaudeCodeExportsPersonaAgents(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	seedTestProcessPersonasAndSkills(t, root)
	exe := brand.ExecutableName()

	res, err := Run(Options{
		ProjectRoot:  root,
		SkipSeat:     true,
		VendorFilter: NormalizeVendorFilter("claude_code"),
	})
	require.NoError(t, err)
	assert.Equal(t, ResultSuccess, res.Status)
	assert.Contains(t, res.AgentsExported, ".claude/agents/"+exe+"-engineer.md")
	assert.True(t, fileutil.Exists(filepath.Join(root, ".claude", "agents", exe+"-engineer.md")))
	assert.True(t, fileutil.Exists(filepath.Join(root, ".claude", "agents", exe+"-tpm.md")))
	assert.Zero(t, wal.ObjectWALRefCountForTest(root), "Run must drain and release WAL/storage opened during agent export before returning")
}

func TestClaudeCodeModelForPersona_AlwaysEmitsInheritWhilePreservingPersonaTier(t *testing.T) {
	t.Parallel()

	// Explicit model_tier still drives ResolvePersonaModelTier (persona default),
	// while generated .claude/agents/*.md frontmatter always emits model: inherit.
	explicitHeavy := map[string]any{
		"id":         "PER-CUSTOM-SCOUT",
		"role":       "scout",
		"title":      "Scout",
		"model_tier": "heavy",
	}
	assert.Equal(t, router.TierHeavy, ResolvePersonaModelTier(explicitHeavy))
	assert.Equal(t, "inherit", ClaudeCodeModelForPersona(explicitHeavy))
	renderedHeavy := RenderClaudeCodeAgentMarkdown(explicitHeavy, "zqk-scout", nil)
	assert.Contains(t, renderedHeavy, "model: inherit\n")
	assert.NotContains(t, renderedHeavy, "model: opus\n")

	// Unrecognized custom persona with no explicit model_tier defaults to inherit
	customUnknown := map[string]any{
		"id":    "PER-CUSTOM-WIDGET",
		"role":  "widget_operator",
		"title": "Widget Operator",
	}
	assert.Equal(t, router.TierInherit, ResolvePersonaModelTier(customUnknown))
	assert.Equal(t, "inherit", ClaudeCodeModelForPersona(customUnknown))
	rendered := RenderClaudeCodeAgentMarkdown(customUnknown, "zqk-widget", nil)
	assert.Contains(t, rendered, "model: inherit\n")
}

func TestStreamInterpreterPersona_ReadOnlyAdvisoryExport(t *testing.T) {
	t.Parallel()
	exe := brand.ExecutableName()

	for _, persona := range []map[string]any{
		{
			"id":         "PER-SYSTEM-STREAM-INTERPRETER",
			"role":       "stream_interpreter",
			"title":      "Stream Interpreter",
			"model_tier": "fast",
			"status":     "approved",
		},
		{
			"id":     "PER-STREAM-INTERPRETER",
			"title":  "Stream Interpreter",
			"status": "approved",
		},
	} {
		slug := derivePersonaAgentSlug(persona)
		assert.Equal(t, exe+"-stream-interpreter", slug)
		assert.Equal(t, claudeReadOnlyTools, ClaudeCodeToolsForPersona(persona))
		assert.Equal(t, "inherit", ClaudeCodeModelForPersona(persona))
		rendered := RenderClaudeCodeAgentMarkdown(persona, slug, nil)
		assert.Contains(t, rendered, "tools: Read, Grep, Glob, Bash\n")
		assert.Contains(t, rendered, "model: inherit\n")
	}
}
