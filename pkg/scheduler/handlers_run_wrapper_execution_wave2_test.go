package scheduler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type wave2PanicDetector struct{}

func (wave2PanicDetector) IsTestCommand(_ string, _ []string) bool {
	panic("synthetic wave2 detector panic")
}

type wave2AlwaysTestDetector struct{}

func (wave2AlwaysTestDetector) IsTestCommand(_ string, _ []string) bool {
	return true
}

func newWave2RunWrapperHandler(t *testing.T, root string, store storagepkg.ObjectStorageProvider, detector TestCommandDetector) *RunWrapperHandler {
	t.Helper()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	h := NewRunWrapperHandlerWithProjectRootAndDetector(store, logger, nil, nil, root, detector).(*RunWrapperHandler)
	t.Cleanup(func() {
		h.StopNotificationContext()
	})
	return h
}

func TestWave2_RunWrapper_PrepareExecutionAndCLIBinaryResolution(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	hEmptyRoot := newWave2RunWrapperHandler(t, "", nil, nil)

	// 1. Inline space-separated "zqk status" resolves CLI binary via env var fallback.
	jobEnvRoot := &ScheduledJob{
		ID:      "SCH-prep-env",
		Command: "zqk status --json",
		EnvironmentVariables: map[string]string{
			zqkenv.ProjectRoot().Name(): root,
		},
	}
	prepEnv := hEmptyRoot.prepareRunWrapperExecution(jobEnvRoot)
	if prepEnv.IsShellScript || len(prepEnv.Args) != 2 || prepEnv.Args[0] != "status" {
		t.Fatalf("unexpected inline split prep: %+v", prepEnv)
	}

	// 2. Inline "zqk version" with no projectRoot and no env falls back to CWD resolution.
	jobCWD := &ScheduledJob{
		ID:      "SCH-prep-cwd",
		Command: "zqk version",
	}
	prepCWD := hEmptyRoot.prepareRunWrapperExecution(jobCWD)
	if prepCWD.Command == "" || len(prepCWD.Args) != 1 {
		t.Fatalf("unexpected cwd fallback prep: %+v", prepCWD)
	}

	// 3. Direct command with no args, negative retry clamping, and single-test dynamic timeout.
	prepSingle := hEmptyRoot.prepareRunWrapperExecution(&ScheduledJob{
		ID:                "SCH-prep-single",
		Command:           "/bin/true",
		RetryCount:        -2,
		RetryDelaySeconds: -5,
	})
	if prepSingle.CmdStr != "/bin/true" || prepSingle.RetryCount != 0 || prepSingle.RetryDelay <= 0 {
		t.Fatalf("unexpected single/clamped prep: %+v", prepSingle)
	}
	hWithRoot := newWave2RunWrapperHandler(t, root, nil, nil)
	prepDynamic := hWithRoot.prepareRunWrapperExecution(&ScheduledJob{
		ID:          "SCH-prep-dynamic-test",
		Command:     "go",
		CommandArgs: []string{"test", "-run", "TestSingleCase", "./pkg/scheduler"},
	})
	if prepDynamic.MaxRuntimeSeconds <= 0 {
		t.Fatalf("expected positive dynamic test timeout, got %d", prepDynamic.MaxRuntimeSeconds)
	}

	// Debug execution start logging with environment variables.
	hWithRoot.logRunWrapperExecutionStart(&ScheduledJob{
		ID:                   "SCH-prep-debug",
		LogLevel:             "debug",
		EnvironmentVariables: map[string]string{"WAVE2_KEY": "wave2_val"},
	}, prepSingle)

	// 4. Test bundle regex command gets default 3600s suite timeout when MaxRuntimeSeconds < 3600.
	prepBundle := hWithRoot.prepareRunWrapperExecution(&ScheduledJob{
		ID:                "SCH-run-wave2-suite",
		Command:           "go",
		CommandArgs:       []string{"test", "-run", "^(TestAlpha|TestBeta)$", "./pkg/scheduler"},
		MaxRuntimeSeconds: 60,
	})
	if prepBundle.MaxRuntimeSeconds != 3600 {
		t.Fatalf("expected bundle default suite timeout 3600, got %d", prepBundle.MaxRuntimeSeconds)
	}

	// 5. Fingerprint guard edge cases: non-string metadata, empty string, matching, and mismatching.
	cmdStr := "go test ./pkg/scheduler"
	matchingFP := FingerprintBundleCommand(cmdStr)
	hWithRoot.warnIfTestBundleMetadataFingerprintMismatch(&ScheduledJob{
		ID:       "SCH-run-fp-missing",
		Metadata: map[string]any{"other": "value"},
	}, cmdStr)
	hWithRoot.warnIfTestBundleMetadataFingerprintMismatch(&ScheduledJob{
		ID:       "SCH-run-fp-nonstring",
		Metadata: map[string]any{KeyBundleCommandFingerprint: 12345},
	}, cmdStr)
	hWithRoot.warnIfTestBundleMetadataFingerprintMismatch(&ScheduledJob{
		ID:       "SCH-run-fp-match",
		Metadata: map[string]any{KeyBundleCommandFingerprint: matchingFP},
	}, cmdStr)
	hWithRoot.warnIfTestBundleMetadataFingerprintMismatch(&ScheduledJob{
		ID:       "SCH-run-fp-mismatch",
		Metadata: map[string]any{KeyBundleCommandFingerprint: "different-fp"},
	}, cmdStr)
}

func TestWave2_RunWrapper_ShellSyntaxValidationAndRedirectStripping(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	h := newWave2RunWrapperHandler(t, root, nil, nil)

	// 1. Nil job and empty command fail closed before execution.
	if err := h.executeRunWrapperCore(context.Background(), nil); err == nil {
		t.Fatalf("expected error for nil job")
	}
	if err := h.executeRunWrapperCore(context.Background(), &ScheduledJob{ID: "SCH-empty-cmd"}); err == nil {
		t.Fatalf("expected error for empty command")
	}

	// 2. Invalid .sh script fails fast via sh -n before execution.
	badScript := filepath.Join(root, "broken.sh")
	if err := fileutil.WriteDurableExecutableFile(badScript, []byte("#!/bin/sh\nif [ 1 -eq 1 ]; then\n  echo missing_fi\n")); err != nil {
		t.Fatalf("write bad script failed: %v", err)
	}
	err := h.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:                "SCH-wave2-syntax-fail",
		Command:           badScript,
		MaxRuntimeSeconds: 15,
	})
	if err == nil || !strings.Contains(err.Error(), "script syntax check failed") {
		t.Fatalf("expected sh -n syntax failure error, got %v", err)
	}

	// 2. Shell redirect stripping across > and >> and non-matching cases.
	cases := []struct {
		script   string
		wantCmd  string
		wantDest string
	}{
		{script: "echo hi", wantCmd: "echo hi", wantDest: ""},
		{script: "echo hi 2>&1", wantCmd: "echo hi 2>&1", wantDest: ""},
		{script: "echo hi > out.log 2>&1", wantCmd: "echo hi", wantDest: "out.log"},
		{script: "echo hi >> append.log 2>&1", wantCmd: "echo hi", wantDest: "append.log"},
	}
	for _, tc := range cases {
		gotCmd, gotDest := stripShellOutputRedirect(tc.script)
		if gotCmd != tc.wantCmd || gotDest != tc.wantDest {
			t.Fatalf("stripShellOutputRedirect(%q) = (%q, %q), want (%q, %q)", tc.script, gotCmd, gotDest, tc.wantCmd, tc.wantDest)
		}
	}

	// 3. Failing shell command with redirect strips redirect during exec and copies stream files to redirect target.
	failOutRel := "redirect-fail.log"
	failErr := h.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:                "SCH-wave2-redir-fail",
		Command:           "echo stdout-line && echo stderr-line >&2 && exit 1 > " + failOutRel + " 2>&1",
		WorkingDirectory:  root,
		MaxRuntimeSeconds: 15,
	})
	if failErr == nil {
		t.Fatalf("expected non-zero exit error for redirect test")
	}
	copied, readErr := fileutil.ReadFile(filepath.Join(root, failOutRel))
	if readErr != nil {
		t.Fatalf("expected redirect target file %s to exist: %v", failOutRel, readErr)
	}
	if !strings.Contains(string(copied), "stdout-line") {
		t.Fatalf("expected copied redirect output to contain stdout-line, got %q", string(copied))
	}

	// 4. Inline shell command forms (including >2 / >3 args) and projectRoot-relative redirect fallback.
	if err := h.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:                "SCH-wave2-inline-sh",
		Command:           "/bin/sh",
		CommandArgs:       []string{"-c", "echo inline-ok", "> inline.log 2>&1"},
		MaxRuntimeSeconds: 15,
	}); err != nil {
		t.Fatalf("inline sh -c execution failed: %v", err)
	}
	if err := h.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:                "SCH-wave2-inline-env",
		Command:           "/usr/bin/env",
		CommandArgs:       []string{"sh", "-c", "echo env-ok", "> env.log 2>&1"},
		MaxRuntimeSeconds: 15,
	}); err != nil {
		t.Fatalf("inline env sh -c execution failed: %v", err)
	}
}

func TestWave2_RunWrapper_TestBundleFailuresPanicAndLogHelpers(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// 1. Test-bundle job failing with Go test output hits testFailures return branch and AppendTestBundleEvent.
	hTest := newWave2RunWrapperHandler(t, root, nil, wave2AlwaysTestDetector{})
	testErr := hTest.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:                "SCH-run-wave2-bundle-fail",
		Command:           "echo '=== RUN   TestSyntheticFail' && echo '--- FAIL: TestSyntheticFail (0.00s)' && echo 'FAIL' && exit 1",
		MaxRuntimeSeconds: 15,
	})
	if testErr == nil || !strings.Contains(testErr.Error(), "test(s) failed") {
		t.Fatalf("expected test bundle failure message, got %v", testErr)
	}

	// 2. Panic recovery inside executeRunWrapperCore converts panic to error cleanly.
	hPanic := newWave2RunWrapperHandler(t, root, nil, wave2PanicDetector{})
	panicErr := hPanic.executeRunWrapperCore(context.Background(), &ScheduledJob{
		ID:       "SCH-wave2-panic-core",
		JobType:  "run_wrapper",
		Category: "verification",
		Command:  "/bin/true",
	})
	if panicErr == nil || !strings.Contains(panicErr.Error(), "job panicked") {
		t.Fatalf("expected recovered panic error, got %v", panicErr)
	}

	// 3. runWrapperHandlePanic: nil recovery, nil job, and >8192 byte stack truncation + event log + notification.
	hNormal := newWave2RunWrapperHandler(t, root, nil, nil)
	if err := hNormal.runWrapperHandlePanic(nil, nil, nil); err != nil {
		t.Fatalf("expected nil when r == nil, got %v", err)
	}
	if err := hNormal.runWrapperHandlePanic(nil, "nil-job-boom", []byte("stack")); err == nil {
		t.Fatalf("expected error for non-nil panic with nil job")
	}
	hugeStack := []byte(strings.Repeat("x", 9000))
	truncErr := hNormal.runWrapperHandlePanic(&ScheduledJob{
		ID:       "SCH-wave2-panic-trunc",
		JobType:  "run_wrapper",
		Category: "ops",
		Command:  "echo boom",
	}, "huge-stack-boom", hugeStack)
	if truncErr == nil || !strings.Contains(truncErr.Error(), "huge-stack-boom") {
		t.Fatalf("expected panic error for huge stack, got %v", truncErr)
	}
	eventsData, readErr := fileutil.ReadFile(JobEventsFilePath(root, "SCH-wave2-panic-trunc"))
	if readErr != nil || !strings.Contains(string(eventsData), "... (truncated)") {
		t.Fatalf("expected truncated panic event logged, err=%v data=%q", readErr, string(eventsData))
	}

	// 4. copyStreamFilesToRedirectTarget: empty args no-op, test bundle normalization, stdout+stderr merge, unwritable dir target.
	copyStreamFilesToRedirectTarget(root, "", "SCH-empty", filepath.Join(root, "nope.log"))
	bundleID := "SCH-run-wave2-copy"
	bundleLogDir := JobLogDir(root, bundleID)
	if err := fileutil.MkdirAll(bundleLogDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bundle log dir failed: %v", err)
	}
	stem := JobLogFileStem(bundleID)
	if err := fileutil.WriteFile(filepath.Join(bundleLogDir, stem+".stdout"), []byte("out-data"), paths.FilePerm600); err != nil {
		t.Fatalf("write stdout failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(bundleLogDir, stem+".stderr"), []byte("err-data"), paths.FilePerm600); err != nil {
		t.Fatalf("write stderr failed: %v", err)
	}
	targetFile := filepath.Join(root, "combined.log")
	copyStreamFilesToRedirectTarget(root, bundleLogDir, bundleID, targetFile)
	// Also cover unwritable target path (directory).
	dirTarget := filepath.Join(root, "target-is-dir")
	if err := fileutil.MkdirAll(dirTarget, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dirTarget failed: %v", err)
	}
	copyStreamFilesToRedirectTarget(root, bundleLogDir, "SCH-regular-copy", dirTarget)

	// 5. writeSeparateJobLogsIfConfigured writes separate .stdout and .stderr when configured.
	cfgDir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config dir failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), []byte("logging:\n  error_log_output: separate\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write zqk.yaml failed: %v", err)
	}
	writeSeparateJobLogsIfConfigured("", "SCH-skip", "a", "b")
	writeSeparateJobLogsIfConfigured(root, "SCH-wave2-sep", "sep-stdout", "sep-stderr")
	sepOut, err := fileutil.ReadFile(JobStdoutFilePath(root, "SCH-wave2-sep"))
	if err != nil || string(sepOut) != "sep-stdout" {
		t.Fatalf("expected separate stdout file, got %q err=%v", string(sepOut), err)
	}
	sepErr, err := fileutil.ReadFile(JobStderrFilePath(root, "SCH-wave2-sep"))
	if err != nil || string(sepErr) != "sep-stderr" {
		t.Fatalf("expected separate stderr file, got %q err=%v", string(sepErr), err)
	}
}
