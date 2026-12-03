package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRosterExportCmd_ClaudeCodeAndForce(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := pkgctx.WithPromoteOnCreate(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()
	exe := brand.ExecutableName()

	// Seed approved skill and two approved personas (engineer + QA) into storage
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                  "ASK-ROSTER-ENG-001",
		objects.FieldKeyKind:                objects.KindAgentSkill,
		objects.FieldKeyTitle:               "Engineering Craft",
		objects.FieldKeyStatus:              objects.ObjectStatusApproved,
		objects.FieldKeyInstructionsSummary: "Write deterministic TDD tests and idiomatic code.",
		objects.FieldKeySchemaVersion:       objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:             "PER-COMMUNITY-SOFTWARE-ENGINEER",
		objects.FieldKeyKind:           objects.KindPersona,
		objects.FieldKeyTitle:          "Software Engineer",
		objects.FieldKeyRole:           "software_engineer",
		objects.FieldKeyStatus:         objects.ObjectStatusApproved,
		objects.FieldKeyDescription:    "Implements scoped features with full test coverage.",
		objects.FieldKeyNeeds:          []any{"Deterministic unit tests"},
		objects.FieldKeyAgentSkillRefs: []any{"ASK-ROSTER-ENG-001"},
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
	}))
	require.NoError(t, provider.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "PER-COMMUNITY-QA-AUDITOR",
		objects.FieldKeyKind:          objects.KindPersona,
		objects.FieldKeyTitle:         "QA Auditor",
		objects.FieldKeyRole:          "qa_auditor",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeyDescription:   "Audits requirements traceability and test gates.",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))

	// 1. Export via CLI
	out, err := executeAgentCommand(t, tempDir, provider, "roster", "export",
		"--vendor", "claude_code",
		"-f", "json",
	)
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload))
	assert.Equal(t, "claude_code", payload["vendor"])
	assert.GreaterOrEqual(t, int(payload["persona_count"].(float64)), 2)

	engPath := filepath.Join(tempDir, ".claude", "agents", exe+"-engineer.md")
	qaPath := filepath.Join(tempDir, ".claude", "agents", exe+"-qa.md")
	require.True(t, fileutil.Exists(engPath))
	require.True(t, fileutil.Exists(qaPath))

	engRaw, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	assert.Contains(t, string(engRaw), "tools: Read, Edit, Write, MultiEdit, Grep, Glob, Bash")
	assert.Contains(t, string(engRaw), "Write deterministic TDD tests and idiomatic code.")

	qaRaw, err := fileutil.ReadFile(qaPath)
	require.NoError(t, err)
	assert.Contains(t, string(qaRaw), "tools: Read, Grep, Glob, Bash")

	// 2. Hand-edit engineer file -> skipped with warning unless --force
	edited := strings.Replace(string(engRaw), "## Boot Step", "## Local Note\nPreserve me\n\n## Boot Step", 1)
	require.NoError(t, fileutil.WriteSecureFile(engPath, []byte(edited)))

	out2, err := executeAgentCommand(t, tempDir, provider, "roster", "export",
		"--vendor", "claude_code",
		"-f", "json",
	)
	require.NoError(t, err)
	assert.Contains(t, out2, "has local edits")
	stillEdited, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	assert.Contains(t, string(stillEdited), "Preserve me")

	// 3. --force overwrites hand-edited file
	_, err = executeAgentCommand(t, tempDir, provider, "roster", "export",
		"--vendor", "claude_code",
		"--force",
		"-f", "json",
	)
	require.NoError(t, err)
	overwritten, err := fileutil.ReadFile(engPath)
	require.NoError(t, err)
	assert.NotContains(t, string(overwritten), "Preserve me")

	// 4. Unsupported vendor returns an error
	_, errBadVendor := executeAgentCommand(t, tempDir, provider, "roster", "export",
		"--vendor", "unsupported_vendor",
		"-f", "json",
	)
	require.Error(t, errBadVendor)
	assert.Contains(t, errBadVendor.Error(), "unsupported roster export vendor")
}
