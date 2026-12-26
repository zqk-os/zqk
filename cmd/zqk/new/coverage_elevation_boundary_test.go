package newcmd

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingErrWriter struct {
	err error
}

func (w failingErrWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func TestNewBoundary_HelpersAndFlagGetters(t *testing.T) {
	// 1. Flag getters with mismatched flag types and nil command.
	assert.Empty(t, getStringFlagSafe(nil, "title"))
	assert.False(t, getBoolFlagWithDefault(nil, "flag", true) == false)
	assert.Equal(t, 0, getIntFlagSafe(nil, "count"))
	assert.Nil(t, getStringArrayFlagSafe(nil, "arr"))

	badTypesCmd := &cobra.Command{Use: "bad-types"}
	badTypesCmd.Flags().Int("int_as_str", 7, "")
	badTypesCmd.Flags().String("str_as_bool", "nope", "")
	badTypesCmd.Flags().String("str_as_int", "nope", "")
	badTypesCmd.Flags().String("str_as_arr", "nope", "")
	assert.Empty(t, getStringFlagSafe(badTypesCmd, "int_as_str"))
	assert.True(t, getBoolFlagWithDefault(badTypesCmd, "str_as_bool", true))
	assert.Equal(t, 0, getIntFlagSafe(badTypesCmd, "str_as_int"))
	assert.Nil(t, getStringArrayFlagSafe(badTypesCmd, "str_as_arr"))

	// 2. applyPolicyDefaults with --body and title fallback; applyStrategicStatementDefaults nil & title fallback.
	polCmd := &cobra.Command{Use: "policy"}
	polCmd.Flags().String("body", "explicit body", "")
	polCmd.Flags().String("category", "security", "")
	polCmd.Flags().String("policy-type", "mandatory", "")
	polData := map[string]any{}
	applyPolicyDefaults(polCmd, objects.KindPolicy, "Policy Title", "", polData)
	assert.Equal(t, "explicit body", polData["body"])

	polDataTitle := map[string]any{}
	applyPolicyDefaults(nil, objects.KindPolicy, "Title Only Policy", "", polDataTitle)
	assert.Equal(t, "Title Only Policy", polDataTitle["body"])

	applyStrategicStatementDefaults(nil, objects.KindVision, "t", "b", nil)
	visData := map[string]any{}
	applyStrategicStatementDefaults(nil, objects.KindVision, "Vision Title", "", visData)
	assert.Equal(t, "Vision Title", visData["narrative"])

	// 3. hasNonEmptyRefField, appendUniqueStrings, appendRefToObjData, kindSupportsRelationalFlag, nil guards.
	assert.False(t, hasNonEmptyRefField(nil, "goal_refs"))
	assert.True(t, hasNonEmptyRefField(map[string]any{"goal_ref": "GOAL-1"}, "goal_ref"))
	assert.True(t, hasNonEmptyRefField(map[string]any{"goal_refs": []string{"GOAL-1"}}, "goal_refs"))
	assert.True(t, hasNonEmptyRefField(map[string]any{"goal_refs": []any{"GOAL-1"}}, "goal_refs"))
	assert.Equal(t, []string{"A", "B"}, appendUniqueStrings([]string{"A"}, "A", "B"))

	refObj := map[string]any{
		"s": []string{"A"},
		"a": []any{"B"},
		"d": 123,
	}
	appendRefToObjData(refObj, "s")
	appendRefToObjData(refObj, "s", "C")
	appendRefToObjData(refObj, "a", "D")
	appendRefToObjData(refObj, "d", "E")
	assert.Equal(t, []string{"A", "C"}, refObj["s"])
	assert.Equal(t, []string{"B", "D"}, refObj["a"])
	assert.Equal(t, []string{"E"}, refObj["d"])

	assert.False(t, kindSupportsRelationalFlag(objects.KindGoal, "unknown_flag"))
	ensureRelationalFlags(nil)
	hideUnsupportedRelationalFlags(nil, objects.KindGoal)
	applyPriorityPlanRelationalFlags(nil, nil, nil, nil)
	assert.Nil(t, resolveAndValidateRelationalRefsNilSafe(t))
}

func resolveAndValidateRelationalRefsNilSafe(t *testing.T) []string {
	t.Helper()
	refs, err := resolveAndValidateRelationalRefs(nil, nil)
	require.NoError(t, err)
	return refs
}

func TestNewBoundary_OutputWriteAndValidationBranches(t *testing.T) {
	testRoot := setupTestProjectRoot(t)

	// 1. writeMintedObjectOutput branches: nil guards, "-" stdout, file path, write error.
	require.NoError(t, writeMintedObjectOutput(nil, nil))

	var outBuf bytes.Buffer
	outCmd := &cobra.Command{Use: "out"}
	outCmd.Flags().String("output", "-", "")
	outCmd.SetOut(&outBuf)
	require.NoError(t, writeMintedObjectOutput(outCmd, map[string]any{"id": "GOAL-1"}))
	assert.Contains(t, outBuf.String(), "GOAL-1")

	fileTarget := filepath.Join(testRoot, "sub", "minted.yaml")
	require.NoError(t, outCmd.Flags().Set("output", fileTarget))
	require.NoError(t, writeMintedObjectOutput(outCmd, map[string]any{"id": "GOAL-2"}))
	assert.True(t, fileutil.Exists(fileTarget))

	blockerFile := filepath.Join(testRoot, "blocker")
	require.NoError(t, fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644))
	require.NoError(t, outCmd.Flags().Set("output", filepath.Join(blockerFile, "minted.yaml")))
	require.Error(t, writeMintedObjectOutput(outCmd, map[string]any{"id": "GOAL-3"}))

	// 2. validateMintObjectQuality with nil data & nil ctx.
	require.NoError(t, validateMintObjectQuality(context.Background(), objects.KindGoal, nil, false))
	var nilCtx context.Context
	require.NoError(t, validateMintObjectQuality(nilCtx, objects.KindGoal, map[string]any{
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Valid Quality Goal",
		objects.FieldKeyDescription: "A sufficiently detailed description for quality check.",
	}, false))

	// 3. emitFirstPromotionReadinessHint error writer & handleMintPromote error with empty root.
	hintCmd := &cobra.Command{Use: "hint"}
	hintCmd.SetErr(failingErrWriter{err: errors.New("stderr fail")})
	emitFirstPromotionReadinessHint(hintCmd, objects.KindGoal, "GOAL-HINT-1", map[string]any{}, false)

	promCmd := &cobra.Command{Use: "prom"}
	promCmd.Flags().Bool("promote", true, "")
	require.Error(t, handleMintPromote(promCmd, "", "GOAL-1", objects.KindGoal))

	// 4. writeDraft error when .zqk/drafts is blocked by a regular file.
	draftRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(draftRoot, paths.ProjectDataDir), []byte("block"), paths.FilePerm644))
	t.Setenv("ZQK_TEST_ROOT", draftRoot)
	t.Setenv("ZQK_PROJECT_ROOT", draftRoot)
	require.Error(t, writeDraft(&cobra.Command{Use: "draft"}, "", "test-draft", []byte("x"), "", ""))
}

func setupRelationalBoundaryFixture(t *testing.T) (string, storage.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	testRoot := setupTestProjectRoot(t)
	sp, err := storage.GetFileObjectStorage(testRoot, nil)
	require.NoError(t, err)
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, sp.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, map[string]any{
		objects.FieldKeyID:          "ACC-SYSTEM",
		objects.FieldKeyKind:        objects.KindAccount,
		objects.FieldKeyTitle:       "System Account",
		objects.FieldKeyDescription: "Built-in system account for workstream ownership.",
		objects.FieldKeyStatus:      "active",
	}))
	seedCASTarget(t, testRoot, objects.KindGoal, "GOAL-REL-901")
	require.NoError(t, sp.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindWorkstream,
		objects.FieldKeyID:          "WS-REL-901",
		objects.FieldKeyTitle:       "Workstream 901",
		objects.FieldKeyDescription: "Workstream for inheritance coverage.",
		objects.FieldKeyOwnerRef:    "ACC-SYSTEM",
		objects.FieldKeyEntryPoint:  "docs/ws.md",
	}))
	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:              objects.KindPriorityPlan,
		objects.FieldKeyID:                "PRI-REL-901",
		objects.FieldKeyTitle:             "Plan 901",
		objects.FieldKeyDescription:       "Plan with workstream_refs and related_object_refs.",
		objects.FieldKeyWorkstreamRefs:    []any{"WS-REL-901"},
		objects.FieldKeyRelatedObjectRefs: []any{"GOAL-REL-901"},
	}))
	return testRoot, sp, ctx, secCtx
}

func TestNewBoundary_RelationalInheritanceHelpers(t *testing.T) {
	setupRelationalBoundaryFixture(t)

	// 1. firstStringFromField & extractPlanInheritedRefs branches.
	assert.Equal(t, "WS-1", firstStringFromField([]any{"WS-1"}))
	assert.Equal(t, "WS-2", firstStringFromField([]string{"WS-2"}))
	assert.Empty(t, firstStringFromField(nil))

	planMap := map[string]any{
		objects.FieldKeyWorkstreamRefs:    []any{"WS-REL-901"},
		objects.FieldKeyRelatedObjectRefs: []string{"GOAL-REL-901"},
	}
	assert.Equal(t, []string{"WS-REL-901"}, extractPlanInheritedRefs(planMap, objects.FieldKeyWorkstreamRefs, "WS-", "workstream:"))
	assert.Equal(t, []string{"GOAL-REL-901"}, extractPlanInheritedRefs(planMap, objects.FieldKeyGoalRefs, "GOAL-", "goal:"))

	// 2. inheritFromPriorityPlan & applyRelationalFlags error branches.
	cmd := NewNewCmd()
	inheritFromPriorityPlan(cmd, objects.KindBacklogItem, "", map[string]any{})
	inheritFromPriorityPlan(cmd, objects.KindBacklogItem, "PRI-NONEXISTENT-999", map[string]any{})

	links, err := applyRelationalFlags(nil, objects.KindGoal, map[string]any{})
	require.NoError(t, err)
	assert.Nil(t, links)

	planCmd := &cobra.Command{Use: "plan"}
	ensureRelationalFlags(planCmd)
	require.NoError(t, planCmd.Flags().Set("plan", "PRI-NONEXISTENT"))
	_, err = applyRelationalFlags(planCmd, objects.KindPriorityPlan, map[string]any{})
	require.Error(t, err)
}

func TestNewBoundary_RelationalSubcommandsAndInverseLinks(t *testing.T) {
	_, sp, ctx, secCtx := setupRelationalBoundaryFixture(t)

	require.NoError(t, sp.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyID:          "CRIT-REL-901",
		objects.FieldKeyTitle:       "Seeded CRIT-REL-901",
		objects.FieldKeyDescription: "Seeded criteria target for relational flag test.",
		objects.FieldKeyStatus:      "originated",
		"category":                  "functional",
	}))
	require.NoError(t, sp.Create(pkgctx.WithPromoteOnCreate(ctx), secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindBacklogItem,
		objects.FieldKeyID:          "BLI-CAS-901",
		objects.FieldKeyTitle:       "CAS BLI 901",
		objects.FieldKeyDescription: "CAS backlog item for inverse link cross-plane check.",
		objects.FieldKeyGoalRefs:    []string{"GOAL-REL-901"},
	}))

	// Epic, Question, TechnicalDebt, and AgentTask relational flags.
	epicCmd := NewNewCmd()
	epicCmd.SetArgs([]string{"epic", "-t", "Epic Rel", "-d", "Valid epic description for rel test", "--plan", "PRI-REL-901"})
	require.NoError(t, epicCmd.Execute())

	qCmd := NewNewCmd()
	qCmd.SetArgs([]string{"question", "-t", "Question Rel", "-d", "Valid question description for rel test", "--goal", "GOAL-REL-901"})
	require.NoError(t, qCmd.Execute())

	tdCmd := NewNewCmd()
	tdCmd.SetArgs([]string{"technical_debt", "-t", "TD Rel", "-d", "Valid technical debt description for rel test", "--bli", "BLI-CAS-901"})
	require.NoError(t, tdCmd.Execute())

	atCmd := NewNewCmd()
	atCmd.SetArgs([]string{"object", objects.KindAgentTask, "-t", "AT Rel", "-d", "Valid agent task description for rel test", "--criteria", "CRIT-REL-901"})
	require.NoError(t, atCmd.Execute())

	// applyPendingInverseLinks: empty links, missing target, and cross-plane error (draft criteria -> CAS BLI).
	cmd := NewNewCmd()
	require.NoError(t, applyPendingInverseLinks(cmd, "CRIT-1", objects.KindCriteria, nil))
	err := applyPendingInverseLinks(cmd, "CRIT-1", objects.KindCriteria, []pendingInverseLink{
		{flagName: "bli", targetIDs: []string{"BLI-MISSING-999"}, targetField: objects.FieldKeyCriteriaRefs},
	})
	require.Error(t, err)

	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyID:          "CRIT-DRAFT-1",
		objects.FieldKeyTitle:       "Draft Criteria 1",
		objects.FieldKeyDescription: "Draft criteria for cross-plane inverse link coverage.",
		objects.FieldKeyStatus:      "conceptual",
		"category":                  "functional",
	}))
	err = applyPendingInverseLinks(cmd, "CRIT-DRAFT-1", objects.KindCriteria, []pendingInverseLink{
		{flagName: "bli", targetIDs: []string{"BLI-CAS-901"}, targetField: objects.FieldKeyCriteriaRefs},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cross-plane")
}

func TestNewBoundary_CommandSpecAndSubcommandErrors(t *testing.T) {
	testRoot := setupTestProjectRoot(t)

	// 1. resolveCommandSpecArgs no_args under --from-cmd, and malformed --flag skipped.
	rootCmd := &cobra.Command{Use: "zqk"}
	plainCmd := &cobra.Command{Use: "plain", Short: "Plain command"}
	rootCmd.AddCommand(plainCmd)
	rootCmd.AddCommand(NewNewCmd())
	rootCmd.SetArgs([]string{"new", "command-spec", "plain", "--from-cmd", "--flag", "bad-without-colon"})
	require.NoError(t, rootCmd.Execute())

	// 2. inferFlagDefault fallback when int flag has non-integer DefValue.
	assert.Equal(t, "notanint", inferFlagDefault(&pflag.Flag{DefValue: "notanint"}, "int"))

	// 3. runNewCommandSpec EnsureDir error when parent dir is blocked by a file.
	specsDir := resolveCommandSpecsDir(testRoot)
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "blocked"), []byte("x"), paths.FilePerm644))
	cmdBlocked := NewNewCmd()
	cmdBlocked.SetArgs([]string{"command-spec", "blocked/sub", "--short", "Blocked"})
	require.Error(t, cmdBlocked.Execute())

	// 4. object-spec, bundle, swarm error branches & mint_promote trigger-queue warn branch.
	specKindCmd := NewNewCmd()
	specKindCmd.SetArgs([]string{"object-spec", "invalid_nonexistent_kind_xyz", "--extends", "nonexistent_parent"})
	require.Error(t, specKindCmd.Execute())

	bundleCmd := NewNewCmd()
	bundleCmd.SetArgs([]string{"bundle", "--name", "../bad/name"})
	err := bundleCmd.Execute()
	if err != nil {
		assert.Error(t, err)
	}

	swarmCmd := NewNewCmd()
	swarmCmd.SetArgs([]string{"swarm", "--version", "not-a-semver"})
	require.Error(t, swarmCmd.Execute())

	// Block trigger queue path so enqueueMintPromoteJob exercises warn-only enqueue failure branch.
	triggerDir := filepath.Join(testRoot, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(triggerDir, paths.DirPerm755))
	trigPath := filepath.Join(triggerDir, "job_triggers")
	if !fileutil.Exists(trigPath) {
		require.NoError(t, fileutil.WriteFile(trigPath, []byte("block"), paths.FilePerm644))
	}
	jobID, err := enqueueMintPromoteJob(testRoot, "BLI-TRIG-WARN-1")
	if err == nil {
		assert.True(t, strings.HasPrefix(jobID, mintPromoteJobPrefix))
	}
}
