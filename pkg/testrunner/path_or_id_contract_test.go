package testrunner_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const helperEnv = "ZQK_TESTRUNNER_HELPER_3107"
const helperLogEnv = "ZQK_TESTRUNNER_HELPER_LOG_3107"

// TestHelperProcessPathOrID is re-executed as a compiled executable by the
// path_or_id contract tests. It records its arguments and exits successfully.
func TestHelperProcessPathOrID(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	logPath := os.Getenv(helperLogEnv)
	line := strings.Join(args, " ") + "\n"
	f, err := fileutil.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		os.Exit(2)
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
	os.Exit(0)
}

type pathOrIDFixture struct {
	proj    testkit.IsolatedTempProject
	tcID    string
	critIDs []string
}

func setupPathOrIDFixture(t *testing.T, suffix, pathOrID string, critIDs []string) pathOrIDFixture {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	sp := proj.FileStorage
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	for _, cid := range critIDs {
		if err := sp.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:          cid,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       cid + " Title",
			objects.FieldKeyDescription: cid + " Description",
			objects.FieldKeyCategory:    "functional",
			objects.FieldKeyStatus:      objects.ObjectStatusAwaitingVerification,
		}); err != nil {
			t.Fatalf("create criteria %s: %v", cid, err)
		}
	}
	tcID := "TST-PATHID-" + suffix
	if err := sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           tcID,
		objects.FieldKeyKind:         objects.KindTestCase,
		objects.FieldKeyTitle:        tcID + " Title",
		objects.FieldKeyDescription:  tcID + " Description",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyPathOrID:     pathOrID,
		objects.FieldKeyCriteriaRefs: critIDs,
	}); err != nil {
		t.Fatalf("create test case: %v", err)
	}
	return pathOrIDFixture{proj: proj, tcID: tcID, critIDs: critIDs}
}

func assertCriteriaNotPassed(t *testing.T, sp storage.ObjectStorageProvider, critIDs []string) {
	t.Helper()
	secCtx := pkgctx.NewSystemSecurityContext()
	for _, cid := range critIDs {
		obj, err := sp.Read(context.Background(), secCtx, cid)
		if err != nil {
			t.Fatalf("read %s: %v", cid, err)
		}
		if obj[objects.FieldKeyStatus] == objects.ObjectStatusComplete {
			t.Errorf("criterion %s was marked complete", cid)
		}
	}
}

func readLogLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read log %s: %v", path, err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func helperCommand(t *testing.T, extra string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	cmd := fmt.Sprintf("%q -test.run=^TestHelperProcessPathOrID$ --", exe)
	if extra != "" {
		cmd += " " + extra
	}
	return cmd
}

func enableHelper(t *testing.T, logPath string) {
	t.Helper()
	t.Setenv(helperEnv, "1")
	t.Setenv(helperLogEnv, logPath)
}

func TestPathOrID_CommandWithArgumentsAppendsCriteria(t *testing.T) {
	critIDs := []string{"CRIT-3107-ARG-1", "CRIT-3107-ARG-2"}
	logPath := filepath.Join(t.TempDir(), "args.log")
	enableHelper(t, logPath)
	fx := setupPathOrIDFixture(t, "ARGS", helperCommand(t, "verify criteria"), critIDs)

	res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{NoBatch: true})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.Status != "passed" || res.PassedCriteria != len(critIDs) {
		t.Fatalf("expected command with arguments to pass, got %+v", res)
	}
	lines := readLogLines(t, logPath)
	if len(lines) != len(critIDs) {
		t.Fatalf("expected %d isolated invocations, got %v", len(critIDs), lines)
	}
	for i, cid := range critIDs {
		want := "verify criteria " + cid
		if lines[i] != want {
			t.Errorf("invocation %d args = %q, want %q", i, lines[i], want)
		}
	}
}

func TestPathOrID_CommandWithArgumentsBatchesCriteria(t *testing.T) {
	critIDs := []string{"CRIT-3107-BAT-1", "CRIT-3107-BAT-2", "CRIT-3107-BAT-3"}
	logPath := filepath.Join(t.TempDir(), "batch.log")
	enableHelper(t, logPath)
	fx := setupPathOrIDFixture(t, "BATCH", helperCommand(t, "verify criteria"), critIDs)

	res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.Status != "passed" || !res.BatchedExecution || res.FallbackTriggered {
		t.Fatalf("expected batched command with arguments to pass, got %+v", res)
	}
	lines := readLogLines(t, logPath)
	want := "verify criteria " + strings.Join(critIDs, " ")
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("batch invocation log = %v, want one line %q", lines, want)
	}
}

func TestPathOrID_CompiledExecutableRunsDirectly(t *testing.T) {
	critIDs := []string{"CRIT-3107-BIN-1"}
	logPath := filepath.Join(t.TempDir(), "bin.log")
	enableHelper(t, logPath)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := fileutil.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(binDir, "compiled-check")
	data, err := fileutil.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(binPath, data, 0755); err != nil {
		t.Fatal(err)
	}
	pathOrID := fmt.Sprintf("%q -test.run=^TestHelperProcessPathOrID$ --", binPath)
	fx := setupPathOrIDFixture(t, "BIN", pathOrID, critIDs)

	invs, err := testrunner.ResolveInvocations(map[string]any{
		objects.FieldKeyPathOrID:     binPath,
		objects.FieldKeyCriteriaRefs: critIDs,
	}, fx.proj.Root)
	if err != nil {
		t.Fatalf("ResolveInvocations: %v", err)
	}
	if len(invs) != 1 || strings.HasPrefix(invs[0].Command, "bash ") {
		t.Fatalf("compiled executable should not be invoked through bash, got %+v", invs)
	}
	if len(invs[0].Args) == 0 || invs[0].Args[0] != binPath {
		t.Fatalf("compiled executable should be executed directly, args=%v", invs[0].Args)
	}

	res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{})
	if err != nil {
		t.Fatalf("RunTestCase: %v", err)
	}
	if res.Status != "passed" {
		t.Fatalf("expected compiled executable to pass, got %+v", res)
	}
	lines := readLogLines(t, logPath)
	if len(lines) != 1 || lines[0] != critIDs[0] {
		t.Fatalf("compiled executable args = %v, want [%s]", lines, critIDs[0])
	}
}

func TestPathOrID_ExistingShellScriptKeepsBashAndCriteria(t *testing.T) {
	critIDs := []string{"CRIT-3107-SH-1", "CRIT-3107-SH-2"}
	fx := setupPathOrIDFixture(t, "SH", "scripts/probe.sh", critIDs)
	script := filepath.Join(fx.proj.Root, "scripts", "probe.sh")
	if err := fileutil.MkdirAll(filepath.Dir(script), 0755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(fx.proj.Root, "probe.log")
	content := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\npwd >> '%s'\nexit 0\n", logPath, logPath)
	if err := fileutil.WriteFile(script, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	invs, err := testrunner.ResolveInvocations(map[string]any{
		objects.FieldKeyPathOrID:     "scripts/probe.sh",
		objects.FieldKeyCriteriaRefs: []string{critIDs[0]},
	}, fx.proj.Root)
	if err != nil {
		t.Fatal(err)
	}
	if len(invs) != 1 || invs[0].Command != "bash scripts/probe.sh "+critIDs[0] {
		t.Fatalf("expected bash invocation for .sh script, got %+v", invs)
	}
	if invs[0].Dir != fx.proj.Root {
		t.Fatalf("working directory = %q, want project root %q", invs[0].Dir, fx.proj.Root)
	}

	res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "passed" {
		t.Fatalf("expected non-executable .sh script run by bash to pass, got %+v", res)
	}
	lines := readLogLines(t, logPath)
	if len(lines) < 2 || lines[0] != strings.Join(critIDs, " ") {
		t.Fatalf("script log = %v, want batch args %q", lines, strings.Join(critIDs, " "))
	}
	root, err := filepath.EvalSymlinks(fx.proj.Root)
	if err != nil {
		root = fx.proj.Root
	}
	cwd, err := filepath.EvalSymlinks(lines[1])
	if err != nil {
		cwd = lines[1]
	}
	if cwd != root {
		t.Errorf("script working directory = %q, want %q", cwd, root)
	}
}

func TestPathOrID_QuotedPathWithSpaces(t *testing.T) {
	critIDs := []string{"CRIT-3107-SPACE-1"}
	fx := setupPathOrIDFixture(t, "SPACE", "", critIDs)
	dir := filepath.Join(fx.proj.Root, "my scripts")
	if err := fileutil.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "probe test.sh")
	logPath := filepath.Join(fx.proj.Root, "space.log")
	content := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\n", logPath)
	if err := fileutil.WriteFile(script, []byte(content), 0755); err != nil {
		t.Fatal(err)
	}

	for _, pathOrID := range []string{`"my scripts/probe test.sh"`, "my scripts/probe test.sh"} {
		_ = fileutil.RemoveAll(logPath)
		invs, err := testrunner.ResolveInvocations(map[string]any{
			objects.FieldKeyPathOrID:     pathOrID,
			objects.FieldKeyCriteriaRefs: critIDs,
		}, fx.proj.Root)
		if err != nil {
			t.Fatalf("ResolveInvocations(%q): %v", pathOrID, err)
		}
		if len(invs) != 1 || len(invs[0].Args) < 2 || invs[0].Args[0] != "bash" || invs[0].Args[1] != "my scripts/probe test.sh" {
			t.Fatalf("path with spaces %q resolved to %+v", pathOrID, invs)
		}
		res := testrunner.ExecuteSubprocess(context.Background(), invs[0])
		if !res.Passed {
			t.Fatalf("path with spaces %q failed: %+v stderr=%q", pathOrID, res, res.Stderr)
		}
		lines := readLogLines(t, logPath)
		if len(lines) != 1 || lines[0] != critIDs[0] {
			t.Fatalf("path with spaces %q script args = %v, want [%s]", pathOrID, lines, critIDs[0])
		}
	}
}

func TestPathOrID_QuotedArgumentIsLiteral(t *testing.T) {
	critIDs := []string{"CRIT-3107-LIT-1"}
	logPath := filepath.Join(t.TempDir(), "literal.log")
	enableHelper(t, logPath)
	marker := filepath.Join(t.TempDir(), "injected")
	fx := setupPathOrIDFixture(t, "LIT", helperCommand(t, fmt.Sprintf("'verify; touch %s'", marker)), critIDs)

	res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{NoBatch: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "passed" {
		t.Fatalf("expected quoted argument to run, got %+v", res)
	}
	if _, statErr := fileutil.Stat(marker); statErr == nil {
		t.Fatalf("quoted shell operator created %s", marker)
	}
	lines := readLogLines(t, logPath)
	want := fmt.Sprintf("verify; touch %s %s", marker, critIDs[0])
	if len(lines) != 1 || lines[0] != want {
		t.Fatalf("literal argument log = %v, want %q", lines, want)
	}
}

func TestPathOrID_GoTestIdentifierPreserved(t *testing.T) {
	invs, err := testrunner.ResolveInvocations(map[string]any{
		objects.FieldKeyPathOrID:     "pkg/testrunner/test_runner_test.go:TestSpecific",
		objects.FieldKeyCriteriaRefs: []string{"CRIT-3107-GO-1"},
	}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(invs) != 1 || invs[0].Command != "go test -v ./pkg/testrunner -run '^TestSpecific$'" {
		t.Fatalf("go test identifier changed: %+v", invs)
	}
}

func TestPathOrID_FailureCasesDoNotPassCriteria(t *testing.T) {
	cases := []struct {
		name     string
		suffix   string
		path     string
		prepare  func(t *testing.T, root string)
		contains []string
	}{
		{
			name:     "missing path",
			suffix:   "MISSING",
			path:     "scripts/does-not-exist.sh",
			contains: []string{"not found", "scripts/does-not-exist.sh"},
		},
		{
			name:   "non-executable file",
			suffix: "NOEXEC",
			path:   "tools/not-executable",
			prepare: func(t *testing.T, root string) {
				p := filepath.Join(root, "tools", "not-executable")
				if err := fileutil.MkdirAll(filepath.Dir(p), 0755); err != nil {
					t.Fatal(err)
				}
				if err := fileutil.WriteFile(p, []byte("not a program\n"), 0644); err != nil {
					t.Fatal(err)
				}
			},
			contains: []string{"not executable", "tools/not-executable"},
		},
		{
			name:     "unmatched quote",
			suffix:   "QUOTE",
			path:     `"./tools/check verify`,
			contains: []string{"malformed", "quote"},
		},
		{
			name:     "shell operator",
			suffix:   "OPERATOR",
			path:     "echo ok; touch injected-3107",
			contains: []string{"malformed", "shell"},
		},
		{
			name:     "missing command with arguments",
			suffix:   "MISSCmd",
			path:     "zqk-missing-tool-3107 verify criteria",
			contains: []string{"not found", "zqk-missing-tool-3107"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			critIDs := []string{"CRIT-3107-" + strings.ToUpper(tc.suffix) + "-1", "CRIT-3107-" + strings.ToUpper(tc.suffix) + "-2"}
			fx := setupPathOrIDFixture(t, tc.suffix, tc.path, critIDs)
			if tc.prepare != nil {
				tc.prepare(t, fx.proj.Root)
			}
			res, err := testrunner.RunTestCase(context.Background(), fx.proj.FileStorage, fx.proj.Root, fx.tcID, testrunner.RunOptions{})
			if err != nil {
				t.Fatalf("RunTestCase returned error instead of failed result: %v", err)
			}
			if res.Status == "passed" || res.PassedCriteria != 0 {
				t.Fatalf("expected failure, got %+v", res)
			}
			var messages []string
			for _, cr := range res.CriteriaResults {
				if cr.Passed {
					t.Errorf("criterion %s reported passed", cr.CriterionID)
				}
				messages = append(messages, cr.Error, cr.Stderr, cr.Command)
			}
			joined := strings.ToLower(strings.Join(messages, "\n"))
			for _, needle := range tc.contains {
				if !strings.Contains(joined, strings.ToLower(needle)) {
					t.Errorf("failure output %q does not mention %q", joined, needle)
				}
			}
			assertCriteriaNotPassed(t, fx.proj.FileStorage, critIDs)
			if _, statErr := fileutil.Stat(filepath.Join(fx.proj.Root, "injected-3107")); statErr == nil {
				t.Errorf("shell operator executed and created injected-3107")
			}
		})
	}
}

func TestPathOrID_DocumentationStatesContract(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{
		filepath.Join(root, "packs", "work", "specs", "test_case.yaml"),
		filepath.Join(root, "packs", "work", "bldr_v2", "test_case_builder.go"),
		filepath.Join(root, ".zqk", "cli", "specs", "test", "run_command.yaml"),
		filepath.Join(root, "pkg", "cli", "bldr_cli_cmd_v1", "test_run_command_builder.go"),
	}
	needles := []string{"split", "argument", "directly", "bash", "working directory", "project root", "not found", "not executable", "malformed"}
	for _, file := range files {
		data, err := fileutil.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		text := strings.ToLower(string(data))
		if strings.Contains(file, "test_case") {
			idx := strings.Index(text, "path_or_id")
			if idx < 0 {
				t.Fatalf("%s has no path_or_id", file)
			}
		}
		for _, needle := range needles {
			if !strings.Contains(text, needle) {
				t.Errorf("%s does not document %q", file, needle)
			}
		}
	}
}

func TestUnresolvedInvocationReason(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	script := filepath.Join(root, "scripts", "check.sh")
	if err := fileutil.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		testCase map[string]any
		want     string
	}{
		{"existing script with criteria", map[string]any{objects.FieldKeyPathOrID: "scripts/check.sh", objects.FieldKeyCriteriaRefs: []any{"CRIT-A"}}, ""},
		{"no linked criteria", map[string]any{objects.FieldKeyPathOrID: "scripts/check.sh"}, "no linked criteria to run"},
		{"missing go test file", map[string]any{objects.FieldKeyPathOrID: "cmd/zqk/system/init_starter_graph_test.go:TestInit", objects.FieldKeyCriteriaRefs: []any{"CRIT-A"}}, "missing test file for CRIT-A"},
		{"empty path_or_id", map[string]any{objects.FieldKeyCriteriaRefs: []any{"CRIT-A"}}, "unbound test case for CRIT-A: path_or_id and verification_suites are missing"},
		{"command not found", map[string]any{objects.FieldKeyPathOrID: "zqk-no-such-runner-3509 verify", objects.FieldKeyCriteriaRefs: []any{"CRIT-A"}}, `command "zqk-no-such-runner-3509" not found`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			invs, err := testrunner.ResolveInvocations(tc.testCase, root)
			if err != nil {
				t.Fatalf("ResolveInvocations: %v", err)
			}
			got := testrunner.UnresolvedInvocationReason(invs)
			if tc.want == "" && got != "" {
				t.Fatalf("reason=%q want runnable", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("reason=%q want it to contain %q", got, tc.want)
			}
		})
	}
}
