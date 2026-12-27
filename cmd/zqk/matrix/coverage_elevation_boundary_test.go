package matrix

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/quality"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

type failingMatrixWriter struct{}

func (failingMatrixWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated matrix write error")
}

func makeBareMatrixCmdWithRoot(root string) *cobra.Command {
	cmd := &cobra.Command{Use: "bare"}
	cmd.SetContext(pkgctx.WithLifecycleProjectRoot(context.Background(), root))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	return cmd
}

func seedMatrixStorageProject(t *testing.T, csvBody string, sessionIDs []string) testkit.IsolatedTempProject {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
		Kind:            "matrix_cvs",
	})
	writeMinimalMatrixProject(t, proj.Root, csvBody)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, id := range sessionIDs {
		obj := map[string]any{
			objects.FieldKeyKind:             objects.KindConvergenceSession,
			objects.FieldKeyID:               id,
			objects.FieldKeyTitle:            "Session " + id,
			objects.FieldKeyStatus:           objects.ObjectStatusDraft,
			objects.FieldKeyCurrentPhase:     "c1_scope",
			objects.FieldKeyOutcomeCharacter: "pending",
			objects.FieldKeySchemaVersion:    objects.DefaultSchemaVersion,
			objects.FieldKeyCreatedAt:        "2030-01-01T00:00:00Z",
			objects.FieldKeyCreatedBy:        "ACC-TEST",
			objects.FieldKeyUpdatedAt:        "2030-01-01T00:00:00Z",
			objects.FieldKeyUpdatedBy:        "ACC-TEST",
		}
		require.NoError(t, proj.FileStorage.Create(ctx, secCtx, obj))
	}
	return proj
}

func attachMatrixStorageContext(cmd *cobra.Command, proj testkit.IsolatedTempProject, buf *bytes.Buffer) {
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	baseCtx := pkgctx.WithCommandOutputWriter(context.Background(), buf)
	baseCtx = pkgctx.WithSecurityContext(baseCtx, pkgctx.NewSystemSecurityContext())
	baseCtx = pkgctx.WithLifecycleProjectRoot(baseCtx, proj.Root)
	cmd.SetContext(cli.WithStorageProvider(baseCtx, proj.FileStorage))
	cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))
}

func execMatrixWithStorage(t *testing.T, proj testkit.IsolatedTempProject, args []string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	root := clitool.NewCommandBuilder("zqk").Build()
	root.PersistentFlags().StringP("format", "f", "", "Output format")
	root.AddCommand(NewMatrixCmd())
	attachMatrixStorageContext(root, proj, &buf)
	root.SetArgs(append([]string{"matrix"}, args...))
	err := root.Execute()
	return buf.String(), err
}

func TestCoverageElevation_FlagAndSetupErrorSeams(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/a.go,pending\n")

	bare := makeBareMatrixCmdWithRoot(projRoot)
	assert.Error(t, NewMatrixDimensionsCmd().RunE(&cobra.Command{Use: "dimensions"}, nil))
	_, err := parseMatrixEvaluateFlags(&cobra.Command{Use: "evaluate"})
	assert.Error(t, err)

	partialEval := &cobra.Command{Use: "evaluate"}
	partialEval.Flags().String("file", "pkg/a.go", "")
	partialEval.Flags().String("dimension", "HCODE", "")
	partialEval.Flags().Bool("auto-mint", false, "")
	partialEval.Flags().String("evaluator", "E", "")
	_, err = parseMatrixEvaluateFlags(partialEval)
	assert.Error(t, err)

	emptyFileEval := NewMatrixEvaluateCmd()
	require.NoError(t, emptyFileEval.Flags().Set("file", "   "))
	_, err = parseMatrixEvaluateFlags(emptyFileEval)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--file must not be empty")

	assert.Error(t, runMatrixInventory(bare, nil))
	partialInv := makeBareMatrixCmdWithRoot(projRoot)
	partialInv.Flags().Bool("duplicates-only", true, "")
	partialInv.Flags().Bool("all", false, "")
	assert.Error(t, runMatrixInventory(partialInv, nil))

	assert.Error(t, runMatrixList(bare, nil))
	assert.Error(t, runMatrixStamp(bare, nil))
	assert.Error(t, runMatrixVerify(bare, nil))
	assert.Error(t, runMatrixUpdate(&cobra.Command{Use: "update"}, nil))
	assert.Error(t, RunMatrixValidate(bare, false, "failed"))

	_, _, err = resolveMatrixTargetFlags(&cobra.Command{Use: "t"})
	assert.Error(t, err)
	_, err = resolveMatrixOutputFormat(&cobra.Command{Use: "t"})
	assert.Error(t, err)
	_, _, err = resolveMatrixFromCmd(bare)
	assert.Error(t, err)

	partialResolve := makeBareMatrixCmdWithRoot(projRoot)
	partialResolve.Flags().String("name", "t", "")
	partialResolve.Flags().String("registry", "", "")
	_, _, err = resolveMatrixFromCmd(partialResolve)
	assert.Error(t, err)

	partialGet := makeBareMatrixCmdWithRoot(projRoot)
	partialGet.Flags().String("name", "t", "")
	partialGet.Flags().String("registry", "", "")
	partialGet.Flags().String("matrix", "", "")
	partialGet.Flags().String("profile", "", "")
	assert.Error(t, runMatrixGet(partialGet, nil))
	assert.Error(t, runMatrixReport(partialGet, nil))
}

func TestCoverageElevation_SetupMatrixEngineCorruptLedger(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/a.go,pending\n")
	ledgerPath := filepath.Join(projRoot, paths.ProjectDataDir, "verification_matrix.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(ledgerPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteSecureFile(ledgerPath, []byte("{corrupt-json")))

	cmd := makeBareMatrixCmdWithRoot(projRoot)
	_, _, _, err := setupMatrixCmd(cmd, defaultMatrixRegistry())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize verification matrix")
}

func TestCoverageElevation_EvaluateYAMLAndResolvedTable(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/clean.go,yes\n")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projRoot, "pkg"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteSecureFile(
		filepath.Join(projRoot, "pkg", "clean.go"),
		[]byte("package pkg\n\nfunc Clean() int { return 1 }\n"),
	))
	require.NoError(t, fileutil.WriteSecureFile(
		filepath.Join(projRoot, "pkg", "bad.go"),
		[]byte("package pkg\n\nconst Version = \"v1.2.3\"\nconst Perm = 0777\n"),
	))

	out, err := executeMatrixCmd(t, []string{"evaluate", "--file", "pkg/clean.go", "--format", "yaml", "--auto-mint=false"})
	require.NoError(t, err)
	assert.Contains(t, out, "filepath: pkg/clean.go")

	outFail, err := executeMatrixCmd(t, []string{"evaluate", "--file", "pkg/bad.go", "--format", "yml", "--auto-mint=false"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scorecard failed policy check")
	assert.Contains(t, outFail, "filepath: pkg/bad.go")

	var tableBuf bytes.Buffer
	sc := &matrix.FileScorecard{
		FilePath:     "pkg/clean.go",
		FileClass:    matrix.ClassSource,
		ContentHash:  "sha256-ok",
		Evaluator:    "PER-HARDCODING-ERADICATION-CZAR",
		Dimension:    "HCODE",
		PolicyID:     "POL-HCODE-001",
		DiamondLabel: "5/5",
	}
	eval := &matrix.PolicyEvaluation{
		Passed: true,
		Remediation: &matrix.RemediationBlock{
			Status:          "resolved",
			TechnicalDebtID: "TDE-101",
			BacklogItemID:   "BLI-202",
		},
	}
	renderMatrixEvaluateTable(&tableBuf, sc, eval)
	assert.Contains(t, tableBuf.String(), "Remediation Status: RESOLVED (Previously TDE-101 / BLI-202)")
}

func TestCoverageElevation_InventoryAllJSONAndYAML(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/a.go,yes\n")
	invPath := filepath.Join(projRoot, paths.ProjectDataDir, "literal_inventory.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(invPath), paths.DirPerm755))
	invJSON := `{"schema_version":"1.0.0","literals":{"zeta_lit":{"literal":"zeta_lit","count":1,"locations":[{"path":"pkg/a.go","line":4}]},"alpha_lit":{"literal":"alpha_lit","count":2,"locations":[{"path":"pkg/a.go","line":1},{"path":"pkg/b.go","line":2}]}}}`
	require.NoError(t, fileutil.WriteSecureFile(invPath, []byte(invJSON)))

	outJSON, err := executeMatrixCmd(t, []string{"inventory", "--all", "--format", "json"})
	require.NoError(t, err)
	assert.Contains(t, outJSON, `"alpha_lit"`)
	assert.Contains(t, outJSON, `"zeta_lit"`)

	outYAML, err := executeMatrixCmd(t, []string{"inventory", "--all", "--format", "yaml"})
	require.NoError(t, err)
	assert.Contains(t, outYAML, "alpha_lit")
	assert.Contains(t, outYAML, "zeta_lit")
}

func TestCoverageElevation_ReportAndValidateErrorPaths(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/a.go,yes\n")

	// Missing name flag error + generic resolveMatrixFromCmd error (lines 19-21 and 35 of report.go)
	bare := &cobra.Command{Use: "report"}
	bare.SetContext(context.Background())
	cli.SetContext(bare, cli.ContextForProjectRoot(""))
	assert.Error(t, runMatrixReport(bare, nil))

	// Unknown matrix alias when matrices ARE configured returns generic error (line 35 of report.go)
	_, err := executeMatrixCmd(t, []string{"report", "--name", "does-not-exist"})
	require.Error(t, err)

	// RunMatrixValidate format output failure (lines 41-43 of validate.go)
	valCmd := NewMatrixValidateCmd()
	valCmd.SetOut(failingMatrixWriter{})
	valCmd.SetErr(failingMatrixWriter{})
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), failingMatrixWriter{})
	ctx = pkgctx.WithLifecycleProjectRoot(ctx, projRoot)
	valCmd.SetContext(ctx)
	cli.SetContext(valCmd, cli.ContextForProjectRoot(projRoot))
	require.NoError(t, valCmd.Flags().Set("format", "json"))
	err = RunMatrixValidate(valCmd, false, "failed")
	require.Error(t, err)
}

func TestCoverageElevation_VerifyCachedHitAndEvalAllError(t *testing.T) {
	projRoot := isolatedMatrixProject(t, "file_path,fully_vetted\npkg/clean.go,yes\n")
	require.NoError(t, fileutil.WriteSecureFile(
		filepath.Join(projRoot, "README.md"),
		[]byte("# clean doc\n"),
	))

	out1, err := executeMatrixCmd(t, []string{"verify", "--file", "README.md"})
	require.NoError(t, err)
	assert.Contains(t, out1, "evaluated")

	out2, err := executeMatrixCmd(t, []string{"verify", "--file", "README.md"})
	require.NoError(t, err)
	assert.Contains(t, out2, "cached pass")

	// Non-existent project root causes EvaluateAll walk error (verify.go:85-87).
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	cmd := NewMatrixVerifyCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithLifecycleProjectRoot(context.Background(), missingRoot))
	cli.SetContext(cmd, cli.ContextForProjectRoot(missingRoot))
	err = runMatrixVerify(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "matrix evaluation failed")
}

func TestCoverageElevation_UpdateAppendCvsAndErrorBranches(t *testing.T) {
	proj := seedMatrixStorageProject(
		t,
		"file_path,fully_vetted\npkg/a.go,pending\npkg/b.go,pending\n",
		[]string{"CVS-SINGLE-001", "CVS-BULK-001"},
	)

	// Single row update with --append-cvs-activity + valid --cvs-id
	out, err := execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--file-path", "pkg/a.go",
		"--set", "fully_vetted=yes", "--append-cvs-activity", "--cvs-id", "CVS-SINGLE-001",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "CVS-SINGLE-001")

	// Bulk update with --append-cvs-activity + valid --cvs-id
	outBulk, err := execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--filter", "fully_vetted=pending",
		"--set", "fully_vetted=yes", "--append-cvs-activity", "--cvs-id", "CVS-BULK-001",
	})
	require.NoError(t, err)
	assert.Contains(t, outBulk, "CVS-BULK-001")

	// Pre-write validation failure for unreadable --cvs-id
	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--file-path", "pkg/a.go",
		"--set", "fully_vetted=pending", "--append-cvs-activity", "--cvs-id", "CVS-DOES-NOT-EXIST",
	})
	require.Error(t, err)

	// Missing --cvs-id and no session_ref_column on both single and bulk updates
	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--file-path", "pkg/a.go",
		"--set", "fully_vetted=pending", "--append-cvs-activity",
	})
	require.Error(t, err)

	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--filter", "fully_vetted=pending",
		"--set", "fully_vetted=yes", "--append-cvs-activity",
	})
	require.Error(t, err)

	// Unknown matrix, bad filter set, and missing row errors
	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "unknown-alias", "--file-path", "pkg/a.go", "--set", "fully_vetted=yes",
	})
	require.Error(t, err)

	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--filter", "fully_vetted=yes", "--set", "malformed_pair",
	})
	require.Error(t, err)

	_, err = execMatrixWithStorage(t, proj, []string{
		"update", "--name", "t", "--file-path", "pkg/not-in-csv.go", "--set", "fully_vetted=yes",
	})
	require.Error(t, err)
}

func TestCoverageElevation_AppendCvsPartialFailureAndResolverErrors(t *testing.T) {
	proj := seedMatrixStorageProject(
		t,
		"file_path,fully_vetted\npkg/a.go,pending\n",
		[]string{"CVS-PARTIAL-OK"},
	)

	cmd := NewMatrixUpdateCmd()
	var buf bytes.Buffer
	attachMatrixStorageContext(cmd, proj, &buf)

	// Partial failure: one valid session succeeds, one missing session fails
	res, err := appendMatrixCvsActivity(
		cmd, "t", "m.csv", false, 1, map[string]string{"fully_vetted": "yes"},
		[]string{"CVS-PARTIAL-OK", "CVS-PARTIAL-MISSING"}, "", nil, nil,
	)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.Equal(t, []string{"CVS-PARTIAL-OK"}, res.Succeeded)
	assert.Contains(t, res.Failed, "CVS-PARTIAL-MISSING")

	// resolveMatrixCvsIDsForAppend empty bulk CvsIDs
	_, err = resolveMatrixCvsIDsForAppend(nil, "session_ref", nil, &quality.MatrixBulkUpdateResult{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no \"session_ref\" values on updated rows")

	// appendMatrixCvsActivity processor error when no project root / storage
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	badCmd := &cobra.Command{Use: "update"}
	badCmd.SetContext(context.Background())
	cli.SetContext(badCmd, cli.ContextForProjectRoot(filepath.Join(t.TempDir(), "missing")))
	_, err = appendMatrixCvsActivity(badCmd, "t", "m.csv", false, 1, nil, []string{"CVS-1"}, "", nil, nil)
	assert.Error(t, err)
}

func TestCoverageElevation_RemediationHookEdgeCasesAndNoTestBinaryReexec(t *testing.T) {
	t.Parallel()

	sc := &matrix.FileScorecard{
		FilePath:     "pkg/sample/a.go",
		Dimension:    "HCODE",
		ContentHash:  "deadbeef",
		Evaluator:    "ast-scanner",
		PolicyID:     "POL-HCODE-001",
		DiamondLabel: "2/5",
	}

	// 1. Nil context + second createRemediationObject (backlog_item) fails + temp file self-deleted triggers defer remove log.
	tmpDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, "bin"), paths.DirPerm755))
	mockBin := filepath.Join(tmpDir, "bin", "zqk")
	script := "#!/bin/sh\nrm -f \"$5\"\nif [ \"$3\" = \"technical_debt\" ]; then\n  printf '%s\\n' 'Created TDE-55555'\n  exit 0\nfi\nprintf '%s\\n' 'simulated bli failure' >&2\nexit 1\n"
	require.NoError(t, fileutil.WriteFile(mockBin, []byte(script), paths.DirPerm755))

	hook := NewZQKRemediationHook(tmpDir)
	var nilCtx context.Context
	_, err := hook.OnPolicyFailure(nilCtx, sc, []string{"violation"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create backlog_item")

	// 2. MkdirAll error when .zqk path is an existing regular file (cross-OS deterministic).
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("not-a-dir")))
	_, err = NewZQKRemediationHook(blockedRoot).OnPolicyFailure(context.Background(), sc, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to ensure temp yaml directory")

	// 3. CreateTemp error on non-existent directory.
	_, err = hook.createRemediationObject(context.Background(), mockBin, filepath.Join(t.TempDir(), "missing-dir"), "technical_debt", "tde", []byte("kind: technical_debt\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create temp tde yaml")
}

func TestRenderMatrixEvaluateTable_PinsLayout(t *testing.T) {
	sc := &matrix.FileScorecard{
		FilePath:     "pkg/bad.go",
		FileClass:    matrix.ClassSource,
		ContentHash:  "sha256-bad",
		Evaluator:    "PER-HARDCODING-ERADICATION-CZAR",
		Dimension:    "HCODE",
		DiamondLabel: "2/5",
		Findings: []matrix.Finding{
			{Line: 3, RuleID: "HC-001", Message: "hardcoded version", Severity: "error"},
		},
	}
	failed := &matrix.PolicyEvaluation{
		ThresholdFailures: []string{"duplicate literals 2 > 1"},
		Remediation: &matrix.RemediationBlock{
			Status:          "open",
			TechnicalDebtID: "TDE-101",
			BacklogItemID:   "BLI-202",
			AssignedPersona: "PER-COMMUNITY-SOFTWARE-ENGINEER",
		},
	}
	passed := &matrix.PolicyEvaluation{Passed: true}

	banner := strings.Repeat("=", 80) + "\n"
	rule := strings.Repeat("-", 80) + "\n"
	header := []string{
		banner,
		"  File Verification Scorecard: pkg/bad.go\n",
		banner,
		"Class        : source\n",
		"Evidence SHA : sha256-bad\n",
		"Evaluator    : PER-HARDCODING-ERADICATION-CZAR\n",
		"Dimension    : HCODE\n",
		"Policy ID    : \n",
		"Score        : 2/5\n",
		"Findings     : 1 issue(s) reported\n",
		"  - [error] line 3: hardcoded version (HC-001)\n",
		rule,
	}

	for _, tc := range []struct {
		name string
		eval *matrix.PolicyEvaluation
		tail []string
	}{
		{name: "failed with remediation", eval: failed, tail: []string{
			"Policy Evaluation: [FAILED] - File violated policy thresholds.\n",
			"  ✖ duplicate literals 2 > 1\n",
			rule,
			"Automatic Kernel Remediation Objects:\n",
			"  Technical Debt : TDE-101\n",
			"  Backlog Item   : BLI-202\n",
			"  Assigned Fixer : PER-COMMUNITY-SOFTWARE-ENGINEER\n",
			"  Remediation    : open\n",
			banner,
		}},
		{name: "passed", eval: passed, tail: []string{
			"Policy Evaluation: [PASSED] - File satisfies all invisible thresholds & rules.\n",
			banner,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			renderMatrixEvaluateTable(&buf, sc, tc.eval)
			want := strings.Join(append(append([]string{}, header...), tc.tail...), "")
			assert.Equal(t, want, buf.String())
		})
	}
}
