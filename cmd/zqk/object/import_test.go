package object

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestInProcess_ObjectImport_PositiveYAML(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	yamlContent := `- id: BLI-IMP-001
  kind: backlog_item
  title: Imported Backlog Item
  description: Valid description of sufficient length for import test.
  problem_statement: Valid problem statement for import test.
  acceptance_considerations: Valid acceptance considerations for import test.
  priority: medium
  priority_tier: P2
  priority_plan_ref: PRI-IMP-001
  milestone_refs: [MIL-IMP-001]
  status: planned
`
	importFile := filepath.Join(tempDir, "items.yaml")
	err = fileutil.WriteFile(importFile, []byte(yamlContent), paths.FilePerm600)
	require.NoError(t, err)

	out, err := executeObjectCommand(t, tempDir, provider, "import", "--file", importFile)
	assert.NoError(t, err, "import output: %s", out)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	readObj, err := provider.Read(ctx, secCtx, "BLI-IMP-001")
	require.NoError(t, err)
	assert.Equal(t, "Imported Backlog Item", readObj[objects.FieldKeyTitle])
}

func TestInProcess_ObjectImport_PositiveJSONUpsert(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	jsonContent := `[
  {
    "id": "BLI-IMP-002",
    "kind": "backlog_item",
    "title": "Imported Upsert Item",
    "description": "Valid description of sufficient length for upsert import test.",
    "problem_statement": "Valid problem statement for upsert test.",
    "acceptance_considerations": "Acceptance considerations for upsert test.",
    "priority": "high",
    "priority_tier": "P1",
    "priority_plan_ref": "PRI-IMP-002",
    "milestone_refs": ["MIL-IMP-002"],
    "status": "planned"
  }
]`
	importFile := filepath.Join(tempDir, "items.json")
	err = fileutil.WriteFile(importFile, []byte(jsonContent), paths.FilePerm600)
	require.NoError(t, err)

	out, err := executeObjectCommand(t, tempDir, provider, "import", "--file", importFile, "--mode", "upsert", "--input-format", "json")
	assert.NoError(t, err, "import upsert output: %s", out)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	readObj, err := provider.Read(ctx, secCtx, "BLI-IMP-002")
	require.NoError(t, err)
	assert.Equal(t, "Imported Upsert Item", readObj[objects.FieldKeyTitle])
}

func TestInProcess_ObjectImport_DryRunAndContinueOnError(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	yamlContent := `- id: BLI-IMP-DRY
  kind: backlog_item
  title: Dry Run Item
  description: Valid description of sufficient length.
  problem_statement: Valid problem statement.
  acceptance_considerations: Valid considerations.
  priority: low
  priority_tier: P3
  priority_plan_ref: PRI-IMP-003
  milestone_refs: [MIL-IMP-003]
  status: planned
`
	importFile := filepath.Join(tempDir, "dry_run.yaml")
	err = fileutil.WriteFile(importFile, []byte(yamlContent), paths.FilePerm600)
	require.NoError(t, err)

	out, err := executeObjectCommand(t, tempDir, provider, "import", "--file", importFile, "--dry-run")
	assert.NoError(t, err, "dry-run output: %s", out)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	exists, err := provider.Exists(ctx, secCtx, "BLI-IMP-DRY")
	require.NoError(t, err)
	assert.False(t, exists, "dry-run should not create object in storage")

	out, err = executeObjectCommand(t, tempDir, provider, "import", "--file", importFile, "--continue-on-error")
	assert.NoError(t, err, "continue-on-error output: %s", out)
}

func TestInProcess_ObjectImport_Negatives(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	// Missing file flag
	_, err = executeObjectCommand(t, tempDir, provider, "import")
	assert.Error(t, err)

	// Non-existent file
	_, err = executeObjectCommand(t, tempDir, provider, "import", "--file", filepath.Join(tempDir, "notfound.yaml"))
	assert.Error(t, err)

	// Corrupted file
	corruptFile := filepath.Join(tempDir, "corrupt.yaml")
	err = fileutil.WriteFile(corruptFile, []byte(":::invalid-yaml:::"), paths.FilePerm600)
	require.NoError(t, err)

	_, err = executeObjectCommand(t, tempDir, provider, "import", "--file", corruptFile)
	assert.Error(t, err)
}

func TestInProcess_ObjectImport_ExportRoundTripWithProvenance_Issue1639(t *testing.T) {
	const goalID = "GOAL-RT-1639-001"
	const goalTitle = "Round trip goal one"
	exportFile := filepath.Join(t.TempDir(), "rt.yaml")

	// Project A: create a goal and export it to YAML (contains created_at, updated_at, created_by, updated_by).
	t.Run("export from project A", func(t *testing.T) {
		projA, cleanupA := setupTestProject(t)
		defer cleanupA()

		providerA, err := storage.NewFileObjectStorageForTest(projA)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, projA, providerA)

		ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
		secCtx := pkgctx.NewSystemSecurityContext()

		err = providerA.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          goalID,
			objects.FieldKeyKind:        objects.KindGoal,
			objects.FieldKeyTitle:       goalTitle,
			objects.FieldKeyDescription: "Round trip goal description long enough for schema validation.",
			objects.FieldKeyStatus:      "proposed",
		})
		require.NoError(t, err)

		projAExport := filepath.Join(projA, "rt.yaml")
		out, err := executeObjectCommand(t, projA, providerA, "export", objects.KindGoal, "--out", projAExport)
		require.NoError(t, err, "export output: %s", out)

		exportedBytes, err := fileutil.ReadFile(projAExport)
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteStandardFile(exportFile, exportedBytes))
		exportedText := string(exportedBytes)
		assert.Contains(t, exportedText, objects.FieldKeyCreatedAt)
		assert.Contains(t, exportedText, objects.FieldKeyUpdatedAt)
		assert.Contains(t, exportedText, objects.FieldKeyCreatedBy)
		assert.Contains(t, exportedText, objects.FieldKeyUpdatedBy)
	})

	// Project B: default create_only import must succeed and object must be retrievable via object get.
	t.Run("import create_only into fresh project B", func(t *testing.T) {
		projB, cleanupB := setupTestProject(t)
		defer cleanupB()

		providerB, err := storage.NewFileObjectStorageForTest(projB)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, projB, providerB)

		outB, err := executeObjectCommand(t, projB, providerB, "import", "--file", exportFile)
		require.NoError(t, err, "create_only import output: %s", outB)
		assert.Contains(t, outB, "imported 1, skipped 0, failed 0")

		getOutB, err := executeObjectCommand(t, projB, providerB, "get", goalID)
		require.NoError(t, err, "get after create_only import output: %s", getOutB)
		assert.Contains(t, getOutB, goalTitle)

		// Re-importing in create_only mode should skip existing object and report it clearly.
		outBSkip, err := executeObjectCommand(t, projB, providerB, "import", "--file", exportFile)
		require.NoError(t, err, "second create_only import output: %s", outBSkip)
		assert.Contains(t, outBSkip, "skipped ["+goalID+"]")
		assert.Contains(t, outBSkip, "imported 0, skipped 1, failed 0")
	})

	// Project C: --mode upsert must succeed both on initial create AND on subsequent update
	// even though rt.yaml carries created_at, updated_at, created_by, updated_by.
	t.Run("import upsert into fresh project C", func(t *testing.T) {
		projC, cleanupC := setupTestProject(t)
		defer cleanupC()

		providerC, err := storage.NewFileObjectStorageForTest(projC)
		require.NoError(t, err)
		testkit.RegisterStorageTestCleanup(t, projC, providerC)

		outC1, err := executeObjectCommand(t, projC, providerC, "import", "--file", exportFile, "--mode", "upsert")
		require.NoError(t, err, "upsert create output: %s", outC1)
		assert.Contains(t, outC1, "imported 1, skipped 0, failed 0")

		getOutC, err := executeObjectCommand(t, projC, providerC, "get", goalID)
		require.NoError(t, err, "get after upsert import output: %s", getOutC)
		assert.Contains(t, getOutC, goalTitle)

		outC2, err := executeObjectCommand(t, projC, providerC, "import", "--file", exportFile, "--mode", "upsert")
		require.NoError(t, err, "upsert update with provenance fields output: %s", outC2)
		assert.Contains(t, outC2, "imported 1, skipped 0, failed 0")
	})
}

func TestInProcess_ObjectImport_CreateOnlyFailsLoudlyOnInvalidObject_Issue1639(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	testCases := []struct {
		name        string
		filename    string
		yamlContent string
		wantID      string
		wantSubstr  string
	}{
		{
			name:     "unknown status",
			filename: "bad_status.yaml",
			yamlContent: `- id: GOAL-BAD-STATUS-001
  kind: goal
  title: Goal with invalid status
  description: Description long enough for validation.
  status: not_a_status
`,
			wantID:     "GOAL-BAD-STATUS-001",
			wantSubstr: "not_a_status",
		},
		{
			name:     "empty title",
			filename: "empty_title.yaml",
			yamlContent: `- id: GOAL-EMPTY-TITLE-001
  kind: goal
  title: ""
  description: Description long enough for validation.
  status: proposed
`,
			wantID:     "GOAL-EMPTY-TITLE-001",
			wantSubstr: "title",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			importFile := filepath.Join(tempDir, tc.filename)
			require.NoError(t, fileutil.WriteFile(importFile, []byte(tc.yamlContent), paths.FilePerm600))

			out, err := executeObjectCommand(t, tempDir, provider, "import", "--file", importFile)
			assert.Error(t, err, "default create_only must exit non-zero on invalid object")
			assert.Contains(t, out, tc.wantID)
			assert.Contains(t, strings.ToLower(out), strings.ToLower(tc.wantSubstr))
			assert.Contains(t, out, "imported 0, skipped 0, failed 1")
		})
	}
}

func TestInProcess_ObjectImport_ContinueOnErrorReportsFailureAndExitsNonZero_Issue1639(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	yamlContent := `- id: GOAL-COE-VALID-001
  kind: goal
  title: First valid goal
  description: Valid description long enough for schema validation.
  status: proposed
- id: GOAL-COE-INVALID-002
  kind: goal
  title: Invalid status goal
  description: Valid description long enough for schema validation.
  status: not_a_status
- id: GOAL-COE-VALID-003
  kind: goal
  title: Second valid goal
  description: Valid description long enough for schema validation.
  status: proposed
`
	importFile := filepath.Join(tempDir, "mixed.yaml")
	require.NoError(t, fileutil.WriteFile(importFile, []byte(yamlContent), paths.FilePerm600))

	out, err := executeObjectCommand(t, tempDir, provider, "import", "--file", importFile, "--continue-on-error")
	assert.Error(t, err, "--continue-on-error must exit non-zero when any object fails")
	assert.Contains(t, out, "failed [GOAL-COE-INVALID-002]")
	assert.Contains(t, out, "not_a_status")
	assert.Contains(t, out, "imported 2, skipped 0, failed 1")

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	exists1, err := provider.Exists(ctx, secCtx, "GOAL-COE-VALID-001")
	require.NoError(t, err)
	assert.True(t, exists1, "first valid object should have been imported")

	exists2, err := provider.Exists(ctx, secCtx, "GOAL-COE-INVALID-002")
	require.NoError(t, err)
	assert.False(t, exists2, "invalid object should not exist in storage")

	exists3, err := provider.Exists(ctx, secCtx, "GOAL-COE-VALID-003")
	require.NoError(t, err)
	assert.True(t, exists3, "second valid object should have been imported")
}

func TestInProcess_ObjectImport_RejectsPathSeparatorID_Issue1639(t *testing.T) {
	tempDir, cleanup := setupTestProject(t)
	defer cleanup()

	provider, err := storage.NewFileObjectStorageForTest(tempDir)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, tempDir, provider)

	hostileIDs := []string{
		"GOAL-../../../../outside_id",
		`GOAL-..\..\outside_id`,
		"GOAL-..hidden",
	}

	for _, hostileID := range hostileIDs {
		yamlContent := "- id: " + hostileID + "\n" +
			"  kind: goal\n" +
			"  title: Hostile ID goal\n" +
			"  description: Description long enough for validation.\n" +
			"  status: proposed\n"
		importFile := filepath.Join(tempDir, "hostile.yaml")
		require.NoError(t, fileutil.WriteFile(importFile, []byte(yamlContent), paths.FilePerm600))

		for _, args := range [][]string{
			{"import", "--file", importFile},
			{"import", "--file", importFile, "--mode", "upsert"},
			{"import", "--file", importFile, "--dry-run"},
		} {
			out, err := executeObjectCommand(t, tempDir, provider, args...)
			assert.Error(t, err, "hostile ID %q must be rejected for args %v", hostileID, args)
			assert.Contains(t, out, hostileID)
		}
	}

	// Verify nothing was written to drafts or outside_id.yaml.
	outsideDraft := filepath.Join(storage.ObjectDraftPlaneRoot(tempDir), "outside_id.yaml")
	_, statErr := fileutil.Stat(outsideDraft)
	assert.True(t, fileutil.IsNotExist(statErr), "hostile ID must not create draft file %s", outsideDraft)
}
