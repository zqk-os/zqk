// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testrunner

import (
	"bytes"
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingAfterChunkReader struct {
	payload []byte
	sent    bool
	err     error
}

func (r *failingAfterChunkReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.payload)
		return n, nil
	}
	return 0, r.err
}

func TestPathOrID_GoTestTargetAndSplitBoundaries(t *testing.T) {
	root := t.TempDir()
	pkgDir := filepath.Join(root, "pkg")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pkg: %v", err)
	}
	binFile := filepath.Join(pkgDir, "custom-runner")
	if err := fileutil.WriteFile(binFile, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write runner: %v", err)
	}

	if goTestTarget("pkg/custom-runner", root) {
		t.Fatal("expected existing non-Go file under pkg/ to return goTestTarget=false")
	}
	if !goTestTarget("pkg/subpkg", root) {
		t.Fatal("expected non-file pkg/ target to return goTestTarget=true")
	}
	if !goTestTarget("pkg/bad 'unclosed", root) {
		t.Fatal("expected malformed quote under pkg/ to return goTestTarget=true")
	}

	args, err := splitPathOrID(`runner "a \"quoted\" \\slash" plain\ space`)
	if err != nil {
		t.Fatalf("splitPathOrID escaped args: %v", err)
	}
	if len(args) != 3 || args[1] != `a "quoted" \slash` || args[2] != "plain space" {
		t.Fatalf("unexpected splitPathOrID tokens: %#v", args)
	}
	if _, err := splitPathOrID("   \t  "); err == nil {
		t.Fatal("expected error for whitespace-only path_or_id")
	}
	if got := quoteArg(""); got != "''" {
		t.Fatalf("quoteArg(\"\") = %q, want ''", got)
	}
	if isExecFormatError(nil) || !isExecFormatError(errors.New("fork/exec: Exec Format Error")) || isExecFormatError(errors.New("permission denied")) {
		t.Fatal("unexpected isExecFormatError classification")
	}
}

func TestPathOrID_CheckScriptAndExecutableBoundaries(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := fileutil.MkdirAll(binDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}

	pathScript := filepath.Join(binDir, "path_runner.sh")
	if err := fileutil.WriteFile(pathScript, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write path_runner.sh: %v", err)
	}
	nonExecOnPath := filepath.Join(binDir, "nonexec_tool")
	if err := fileutil.WriteFile(nonExecOnPath, []byte("plain text"), paths.FilePerm644); err != nil {
		t.Fatalf("write nonexec_tool: %v", err)
	}
	dirSh := filepath.Join(root, "dir.sh")
	if err := fileutil.MkdirAll(dirSh, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dir.sh: %v", err)
	}
	unreadableSh := filepath.Join(root, "unreadable.sh")
	if err := fileutil.WriteFile(unreadableSh, []byte("#!/bin/sh\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write unreadable.sh: %v", err)
	}
	if err := os.Chmod(unreadableSh, 0o000); err != nil {
		t.Fatalf("chmod unreadable.sh: %v", err)
	}
	t.Cleanup(func() {
		if chmodErr := os.Chmod(unreadableSh, paths.FilePerm600); chmodErr != nil {
			t.Logf("restore unreadable.sh permissions: %v", chmodErr)
		}
	})

	// Leading empty PATH element exercises pathHasNonExecutable's empty dir -> "." branch.
	t.Setenv("PATH", string(os.PathListSeparator)+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if msg := checkScriptFile("path_runner.sh", root, "path_runner.sh"); msg != "" {
		t.Fatalf("expected script on PATH to validate, got %q", msg)
	}
	if msg := checkScriptFile("dir.sh", root, "dir.sh"); !strings.Contains(msg, "is a directory") {
		t.Fatalf("expected directory error for dir.sh, got %q", msg)
	}
	if msg := checkScriptFile("unreadable.sh", root, "unreadable.sh"); !strings.Contains(msg, "not readable") {
		t.Fatalf("expected unreadable error for unreadable.sh, got %q", msg)
	}

	if msg := checkExecutable("sh", root, "sh"); msg != "" {
		t.Fatalf("expected sh on PATH to validate, got %q", msg)
	}
	if msg := checkExecutable("nonexec_tool", root, "nonexec_tool"); !strings.Contains(msg, "not executable") {
		t.Fatalf("expected non-executable error on PATH, got %q", msg)
	}
	if msg := checkExecutable("./missing_bin", root, "./missing_bin"); !strings.Contains(msg, "not found") {
		t.Fatalf("expected not found error for ./missing_bin, got %q", msg)
	}
	if msg := checkExecutable("./dir.sh", root, "./dir.sh"); !strings.Contains(msg, "is a directory") {
		t.Fatalf("expected directory error for ./dir.sh, got %q", msg)
	}
}

func TestRunnerScriptAndBatchCommandHelpers(t *testing.T) {
	root := t.TempDir()
	scriptsDir := filepath.Join(root, "scripts")
	if err := fileutil.MkdirAll(scriptsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir scripts: %v", err)
	}
	shFile := filepath.Join(scriptsDir, "verify.sh")
	if err := fileutil.WriteFile(shFile, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write verify.sh: %v", err)
	}
	plainFile := filepath.Join(scriptsDir, "verify_bin")
	if err := fileutil.WriteFile(plainFile, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write verify_bin: %v", err)
	}

	if r, ok := resolveRunnerScript("  ", root); ok || r != "" {
		t.Fatalf("expected empty resolveRunnerScript to fail, got %q %v", r, ok)
	}
	if r, ok := resolveRunnerScript("pkg/testrunner", root); ok || r != "" {
		t.Fatalf("expected Go pkg target to fail resolveRunnerScript, got %q %v", r, ok)
	}
	if r, ok := resolveRunnerScript("scripts/verify.sh", root); !ok || r != "scripts/verify.sh" {
		t.Fatalf("expected scripts/verify.sh to resolve, got %q %v", r, ok)
	}
	if r, ok := resolveRunnerScript("scripts/missing.sh", root); ok || r != "" {
		t.Fatalf("expected missing script to fail, got %q %v", r, ok)
	}

	// Basename fallback when cwd contains the script.
	t.Chdir(scriptsDir)
	if r, ok := resolveRunnerScript("other/verify.sh", filepath.Join(root, "nonexistent")); !ok || r != "other/verify.sh" {
		t.Fatalf("expected basename fallback to resolve verify.sh, got %q %v", r, ok)
	}

	if r, ok := resolveRunnerFromCmd("bash scripts/verify.sh CRIT-1", "CRIT-1", root); !ok || r != "scripts/verify.sh" {
		t.Fatalf("resolveRunnerFromCmd bash failed: %q %v", r, ok)
	}
	if r, ok := resolveRunnerFromCmd("sh scripts/verify.sh CRIT-1", "CRIT-1", root); !ok || r != "scripts/verify.sh" {
		t.Fatalf("resolveRunnerFromCmd sh failed: %q %v", r, ok)
	}
	if got := BuildBatchCommand("bash scripts/verify.sh", []string{"C1", "C2"}); got != "bash scripts/verify.sh C1 C2" {
		t.Fatalf("BuildBatchCommand bash = %q", got)
	}
	if got := BuildBatchCommand("scripts/verify.sh", []string{"C1", "C2"}); got != "bash scripts/verify.sh C1 C2" {
		t.Fatalf("BuildBatchCommand .sh = %q", got)
	}
	if got := BuildBatchCommand("scripts/verify_bin", []string{"C1", "C2"}); got != "scripts/verify_bin C1 C2" {
		t.Fatalf("BuildBatchCommand plain = %q", got)
	}

	nonDirectBatch := invocationBatch{
		runner:      "scripts/verify.sh",
		invocations: []CriterionInvocation{{CriterionID: "C1", Command: "bash scripts/verify.sh C1"}},
	}
	if got := batchCommandFor(nonDirectBatch, []string{"C1", "C2"}); got != "bash scripts/verify.sh C1 C2" {
		t.Fatalf("batchCommandFor non-direct = %q", got)
	}
	if args := batchArgsFor(nonDirectBatch, []string{"C1"}); args != nil {
		t.Fatalf("expected nil batchArgsFor for non-direct batch, got %v", args)
	}
	if r := getRunnerExecutable(CriterionInvocation{CriterionID: "CRIT-1", Command: "bash scripts/verify.sh CRIT-1"}, root); r != "scripts/verify.sh" {
		t.Fatalf("getRunnerExecutable fallback = %q", r)
	}
	if batches := groupInvocations(nil, root); len(batches) != 0 {
		t.Fatalf("expected 0 batches for empty invocations, got %d", len(batches))
	}
}

func TestBuildDefaultCommandAndResolveInvocationsRunner(t *testing.T) {
	root := t.TempDir()
	shFile := filepath.Join(root, "check.sh")
	if err := fileutil.WriteFile(shFile, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write check.sh: %v", err)
	}
	binFile := filepath.Join(root, "check_bin")
	if err := fileutil.WriteFile(binFile, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write check_bin: %v", err)
	}

	if got := buildDefaultCommand("pkg/does_not_exist_test.go", "CRIT-MISS", root); !strings.Contains(got, "missing test file for CRIT-MISS") {
		t.Fatalf("expected missing test file command, got %q", got)
	}
	if got := buildDefaultCommand("check.sh", "CRIT-SH", root); got != "bash check.sh CRIT-SH" {
		t.Fatalf("expected bash check.sh CRIT-SH, got %q", got)
	}
	if got := buildDefaultCommand("check_bin", "CRIT-BIN", root); got != "check_bin CRIT-BIN" {
		t.Fatalf("expected check_bin CRIT-BIN, got %q", got)
	}

	tc := map[string]any{
		objects.FieldKeyCriteriaRefs:       []string{"CRIT-SUITE-1"},
		objects.FieldKeyVerificationSuites: []string{"CRIT-SUITE-1: bash check.sh CRIT-SUITE-1"},
	}
	invs, err := ResolveInvocations(tc, root)
	if err != nil {
		t.Fatalf("ResolveInvocations: %v", err)
	}
	if len(invs) != 1 || invs[0].RunnerExecutable != "check.sh" {
		t.Fatalf("expected RunnerExecutable=check.sh, got %+v", invs)
	}
}

func TestExecuteSubprocess_ExecFormatFallbackAndEmptyShell(t *testing.T) {
	root := t.TempDir()
	// Executable text file WITHOUT a shebang triggers ENOEXEC (exec format error) on
	// direct execve and exercises startSubprocessWithFallback's shell fallback branch.
	noShebang := filepath.Join(root, "no_shebang_runner")
	if err := fileutil.WriteFile(noShebang, []byte("echo fallback-executed \"$1\"\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write no_shebang_runner: %v", err)
	}

	t.Setenv("SHELL", "")
	res := ExecuteSubprocess(context.Background(), CriterionInvocation{
		CriterionID:     "CRIT-FALLBACK-1",
		Command:         noShebang + " CRIT-FALLBACK-1",
		Dir:             root,
		DirectExecution: true,
		Args:            []string{noShebang, "CRIT-FALLBACK-1"},
	})
	if !res.Passed || !strings.Contains(res.Stdout, "fallback-executed CRIT-FALLBACK-1") {
		t.Fatalf("expected shell fallback to pass, got %+v", res)
	}

	// Verify createEphemeralTmpDir error branch when TMPDIR parent does not exist.
	t.Setenv("TMPDIR", filepath.Join(root, "missing-parent-dir"))
	tmpDir, cleanup := createEphemeralTmpDir("zqk-test-missing-")
	cleanup()
	if tmpDir != "" {
		t.Fatalf("expected empty tmpDir on MkdirTemp failure, got %q", tmpDir)
	}
}

func newBoundaryTestEnv(t *testing.T) (string, storage.ObjectStorageProvider, context.Context, *pkgctx.SecurityContext) {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	return proj.Root, proj.FileStorage, pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext()), pkgctx.NewSystemSecurityContext()
}

func TestLifecycleHelpers_GuardAndErrorBranches(t *testing.T) {
	root, sp, ctx, secCtx := newBoundaryTestEnv(t)

	// markCriterionComplete returns error when criterion does not exist.
	if err := markCriterionComplete(ctx, secCtx, sp, root, "TC-1", "CRIT-MISSING"); err == nil {
		t.Fatal("expected error when marking nonexistent criterion complete")
	}

	// resolveCriterionDisparityInterrupt blank guards and unwritable project root.
	resolveCriterionDisparityInterrupt("", "TC-1", "CRIT-1")
	resolveCriterionDisparityInterrupt(root, "TC-1", "")
	blockingFile := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(blockingFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	resolveCriterionDisparityInterrupt(blockingFile, "TC-1", "CRIT-1")

	// emitCriterionCompletionShockwaves skips empty and duplicate criterion IDs.
	emitCriterionCompletionShockwaves(ctx, sp, root, []string{"", "CRIT-DUP", "CRIT-DUP"})

	// captureTestRunRollbackSnapshot guards: nil/empty, empty states, and unwritable root.
	captureTestRunRollbackSnapshot(ctx, secCtx, nil, root, "TC-1", map[string]any{})
	captureTestRunRollbackSnapshot(ctx, secCtx, sp, "", "TC-1", map[string]any{})
	captureTestRunRollbackSnapshot(ctx, secCtx, sp, root, "TC-MISSING", map[string]any{
		objects.FieldKeyCriteriaRefs: []string{"CRIT-A", "CRIT-A"},
	})

	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "TST-UNWRITABLE",
		objects.FieldKeyKind:        objects.KindTestCase,
		objects.FieldKeyTitle:       "Unwritable rollback test",
		objects.FieldKeyDescription: "Unwritable rollback test desc",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("create TST-UNWRITABLE: %v", err)
	}
	captureTestRunRollbackSnapshot(ctx, secCtx, sp, blockingFile, "TST-UNWRITABLE", map[string]any{
		objects.FieldKeyID: "TST-UNWRITABLE",
	})
}

func TestBatchUpdateFailureAndFinalizeCompletionBranches(t *testing.T) {
	root, sp, ctx, secCtx := newBoundaryTestEnv(t)

	runnerScript := filepath.Join(root, "batch_ok.sh")
	if err := fileutil.WriteFile(runnerScript, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write batch_ok.sh: %v", err)
	}

	for _, cid := range []string{"CRIT-B1", "CRIT-B2"} {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       cid,
			objects.FieldKeyDescription: "Boundary test criterion " + cid,
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
			objects.FieldKeyCategory:    "test",
		}); err != nil {
			t.Fatalf("create %s: %v", cid, err)
		}
	}

	failSP := &failingStorageProvider{ObjectStorageProvider: sp, failID: "CRIT-B2"}
	batch := invocationBatch{
		runner: "batch_ok.sh",
		invocations: []CriterionInvocation{
			{CriterionID: "CRIT-B1", Dir: root, Command: "bash batch_ok.sh CRIT-B1"},
			{CriterionID: "CRIT-B2", Dir: root, Command: "bash batch_ok.sh CRIT-B2"},
		},
	}
	res := &TestRunResult{TotalCriteria: 2}
	passed, passedIDs := runBatchInvocation(ctx, secCtx, failSP, root, "TST-BATCH", batch, 10*time.Second, res)
	if !passed || len(passedIDs) != 1 || res.PassedCriteria != 1 || res.FailedCriteria != 1 {
		t.Fatalf("unexpected batch partial update failure outcome: passed=%v ids=%v res=%+v", passed, passedIDs, res)
	}

	// Test RunTestCase activation failure swallowed on originated test_case.
	origCtx := pkgctx.NewSystemContext()
	if err := sp.Create(origCtx, secCtx, map[string]any{
		objects.FieldKeyID:           "TST-ACT-FAIL",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyTitle:        "Originated activation fail",
		objects.FieldKeyDescription:  "Originated activation fail desc",
		objects.FieldKeyStatus:       objects.ObjectStatusOriginated,
		objects.FieldKeyCriteriaRefs: []string{"CRIT-B1"},
		objects.FieldKeyPathOrID:     runnerScript,
	}); err != nil {
		t.Fatalf("create TST-ACT-FAIL: %v", err)
	}
	actFailSP := &failingStorageProvider{ObjectStorageProvider: sp, failID: "TST-ACT-FAIL"}
	runRes, err := RunTestCase(ctx, actFailSP, root, "TST-ACT-FAIL", RunOptions{Timeout: 10 * time.Second})
	if err != nil || runRes.PassedCriteria != 1 {
		t.Fatalf("expected RunTestCase to proceed despite activation error, got res=%+v err=%v", runRes, err)
	}
}

type readOverrideStorageProvider struct {
	storage.ObjectStorageProvider
	overrideID    string
	overrideField string
	overrideVal   any
}

func (r *readOverrideStorageProvider) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, err := r.ObjectStorageProvider.Read(ctx, secCtx, id)
	if err != nil || obj == nil || id != r.overrideID {
		return obj, err
	}
	clone := make(map[string]any, len(obj)+1)
	for k, v := range obj {
		clone[k] = v
	}
	if r.overrideVal == nil {
		delete(clone, r.overrideField)
	} else {
		clone[r.overrideField] = r.overrideVal
	}
	return clone, nil
}

func TestFinalizeTestCaseCompletion_RemainingOpenCountBranches(t *testing.T) {
	root, sp, ctx, secCtx := newBoundaryTestEnv(t)

	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-FIN-DONE",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Done crit",
		objects.FieldKeyDescription: "Done crit desc",
		objects.FieldKeyStatus:      objects.ObjectStatusComplete,
		objects.FieldKeyCategory:    "test",
	}); err != nil {
		t.Fatalf("create CRIT-FIN-DONE: %v", err)
	}
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          "CRIT-FIN-OPEN",
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Open crit",
		objects.FieldKeyDescription: "Open crit desc",
		objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
		objects.FieldKeyCategory:    "test",
	}); err != nil {
		t.Fatalf("create CRIT-FIN-OPEN: %v", err)
	}

	// Case 1: invalid non-integer remaining_open_count + active -> complete transition.
	tc1 := map[string]any{
		objects.FieldKeyID:           "TST-FIN-1",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyTitle:        "Finalize complete",
		objects.FieldKeyDescription:  "Finalize complete desc",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs: []string{"CRIT-FIN-DONE"},
	}
	if err := sp.Create(ctx, secCtx, tc1); err != nil {
		t.Fatalf("create TST-FIN-1: %v", err)
	}
	badCountSP := &readOverrideStorageProvider{
		ObjectStorageProvider: sp,
		overrideID:            "TST-FIN-1",
		overrideField:         objects.FieldKeyRemainingOpenCount,
		overrideVal:           "not-an-int",
	}
	res1 := &TestRunResult{TotalCriteria: 1, PassedCriteria: 1}
	finalizeTestCaseCompletion(ctx, secCtx, badCountSP, root, "TST-FIN-1", objects.ObjectStatusActive, tc1, res1)
	if !res1.TestCaseCompleted || res1.RemainingOpenCount != 0 {
		t.Fatalf("expected TST-FIN-1 completed with RemainingOpenCount=0, got %+v", res1)
	}

	// Case 2: missing remaining_open_count with open criterion.
	tc2 := map[string]any{
		objects.FieldKeyID:           "TST-FIN-2",
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyTitle:        "Finalize missing count",
		objects.FieldKeyDescription:  "Finalize missing count desc",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyCriteriaRefs: []string{"CRIT-FIN-OPEN"},
	}
	if err := sp.Create(ctx, secCtx, tc2); err != nil {
		t.Fatalf("create TST-FIN-2: %v", err)
	}
	missingCountSP := &readOverrideStorageProvider{
		ObjectStorageProvider: sp,
		overrideID:            "TST-FIN-2",
		overrideField:         objects.FieldKeyRemainingOpenCount,
		overrideVal:           nil,
	}
	res2 := &TestRunResult{TotalCriteria: 1}
	finalizeTestCaseCompletion(ctx, secCtx, missingCountSP, root, "TST-FIN-2", objects.ObjectStatusActive, tc2, res2)
	if res2.RemainingOpenCount != 1 || res2.TestCaseCompleted {
		t.Fatalf("expected RemainingOpenCount=1 and incomplete, got %+v", res2)
	}

	// Case 3: stale remaining_open_count=0 while an open criterion still exists.
	staleZeroSP := &readOverrideStorageProvider{
		ObjectStorageProvider: sp,
		overrideID:            "TST-FIN-2",
		overrideField:         objects.FieldKeyRemainingOpenCount,
		overrideVal:           0,
	}
	res3 := &TestRunResult{TotalCriteria: 1}
	finalizeTestCaseCompletion(ctx, secCtx, staleZeroSP, root, "TST-FIN-2", objects.ObjectStatusActive, tc2, res3)
	if res3.RemainingOpenCount != 1 {
		t.Fatalf("expected reconciled RemainingOpenCount=1, got %d", res3.RemainingOpenCount)
	}
}

type stubDirEntry struct {
	name string
	dir  bool
}

func (s stubDirEntry) Name() string               { return s.name }
func (s stubDirEntry) IsDir() bool                { return s.dir }
func (s stubDirEntry) Type() os.FileMode          { return 0 }
func (s stubDirEntry) Info() (os.FileInfo, error) { return nil, nil }

func TestContaminationAndParallelSafety_BoundaryErrors(t *testing.T) {
	root := t.TempDir()
	yamlPath := filepath.Join(root, "spec.yaml")
	if err := fileutil.WriteFile(yamlPath, []byte("k: v\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write spec.yaml: %v", err)
	}

	snap := make(PlaneSnapshot)
	if err := snapshotPlaneEntry(root, yamlPath, stubDirEntry{name: "spec.yaml"}, errors.New("walk boom"), snap); err == nil {
		t.Fatal("expected walkErr propagation")
	}
	if err := snapshotPlaneEntry(root, filepath.Join(root, "missing.yaml"), stubDirEntry{name: "missing.yaml"}, nil, snap); err == nil {
		t.Fatal("expected read error for missing yaml")
	}
	// Relative base + absolute path triggers filepath.Rel error fallback to full path.
	if err := snapshotPlaneEntry("relative/plane", yamlPath, stubDirEntry{name: "spec.yaml"}, nil, snap); err != nil {
		t.Fatalf("expected filepath.Rel fallback to succeed, got %v", err)
	}
	if snap[yamlPath] == "" {
		t.Fatalf("expected snapshot keyed by absolute path fallback, got %v", snap)
	}

	// Parallel safety: analyzeTestFile with filepath.Rel fallback + chained selector call.
	testSrc := "package sample\nimport \"testing\"\nfunc getT(t *testing.T) *testing.T { return t }\nfunc TestChained(t *testing.T) { getT(t).Parallel() }\n"
	testFile := filepath.Join(root, "chained_test.go")
	if err := fileutil.WriteFile(testFile, []byte(testSrc), paths.FilePerm644); err != nil {
		t.Fatalf("write chained_test.go: %v", err)
	}
	fset := token.NewFileSet()
	res, err := analyzeTestFile(fset, "relative/root", testFile)
	if err != nil {
		t.Fatalf("analyzeTestFile: %v", err)
	}
	if len(res) != 1 || res[0].File != testFile {
		t.Fatalf("expected abs path fallback in analyzeTestFile, got %+v", res)
	}
	// Verify parser call expression helper directly on non-ident receiver.
	if _, parseErr := parser.ParseFile(fset, testFile, nil, 0); parseErr != nil {
		t.Fatalf("parse check: %v", parseErr)
	}
}

func TestStreamAndRaceGate_ErrorBoundaries(t *testing.T) {
	root := t.TempDir()

	// 1. scanTestStream drain error path when line exceeds maxBuf and subsequent read fails.
	reader := &failingAfterChunkReader{
		payload: bytes.Repeat([]byte("x"), 256),
		err:     errors.New("simulated drain read error"),
	}
	var out bytes.Buffer
	_, scanErr := scanTestStream(context.Background(), reader, io.Discard, &out, time.Now(), 64)
	if scanErr == nil {
		t.Fatal("expected scanner token-too-long error")
	}

	// 2. StreamTests fails cleanly when go binary is unavailable on PATH.
	t.Setenv("PATH", t.TempDir())
	if _, err := StreamTests(context.Background(), StreamOptions{ProjectRoot: root, Pkg: "./..."}, &out); err == nil {
		t.Fatal("expected StreamTests error when go binary is missing from PATH")
	}

	// 3. RunRaceGate captures non-ExitError when go binary is unavailable on PATH.
	raceRes, err := RunRaceGate(context.Background(), RaceGateConfig{
		PackagePath: "./...",
		ProjectRoot: root,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("RunRaceGate returned unexpected fatal error: %v", err)
	}
	if raceRes.Passed || raceRes.ExitCode != 1 || raceRes.Error == "" {
		t.Fatalf("expected non-ExitError capture in RunRaceGate, got %+v", raceRes)
	}
}
