package testrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/rollback"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ResolveInvocations determines the commands to execute for each criterion linked to the test case.
// Generic across any language, script, or executable command.
func ResolveInvocations(testCase map[string]any, projectRoot string) ([]CriterionInvocation, error) {
	if testCase == nil {
		return nil, errfmt.Errorf("test_case object is nil")
	}

	critRefs := lifecycle.StringRefsFromAny(testCase[objects.FieldKeyCriteriaRefs])
	pathOrID, _ := testCase[objects.FieldKeyPathOrID].(string)
	suitesRaw := testCase[objects.FieldKeyVerificationSuites]
	suites := lifecycle.StringRefsFromAny(suitesRaw)

	var invocations []CriterionInvocation

	// 1. Check if verification_suites provides explicit criterion-mapped commands
	critToCmd := make(map[string]string)
	for _, suite := range suites {
		suite = strings.TrimSpace(suite)
		if idx := strings.Index(suite, ":"); idx != -1 {
			prefix := strings.TrimSpace(suite[:idx])
			cmdPart := strings.TrimSpace(suite[idx+1:])
			if strings.HasPrefix(prefix, "CRIT-") {
				critToCmd[prefix] = cmdPart
				continue
			}
		}
		// If not prefixed, treat as standalone command
		if len(critRefs) > 0 && len(critToCmd) == 0 {
			critToCmd[critRefs[0]] = suite
		}
	}

	// 2. If individual mappings exist, build invocations for them
	if len(critToCmd) > 0 {
		for _, cid := range critRefs {
			cmdStr, exists := critToCmd[cid]
			runner := ""
			inv := CriterionInvocation{
				CriterionID: cid,
				Dir:         projectRoot,
			}
			if !exists {
				// Fallback to pathOrID if available
				inv = pathOrIDInvocation(pathOrID, cid, projectRoot)
			} else {
				if r, ok := resolveRunnerFromCmd(cmdStr, cid, projectRoot); ok {
					runner = r
				}
				inv.Command = cmdStr
				inv.RunnerExecutable = runner
			}
			invocations = append(invocations, inv)
		}
		return invocations, nil
	}

	// 3. Fallback to path_or_id for each linked criterion
	if pathOrID != "" {
		for _, cid := range critRefs {
			invocations = append(invocations, pathOrIDInvocation(pathOrID, cid, projectRoot))
		}
		return invocations, nil
	}

	// 4. Default: verification commands
	for _, cid := range critRefs {
		invocations = append(invocations, CriterionInvocation{
			CriterionID: cid,
			Command:     fmt.Sprintf("echo 'unbound test case for %s: path_or_id and verification_suites are missing' >&2; exit 1", cid),
			Dir:         projectRoot,
		})
	}

	return invocations, nil
}

func pathOrIDInvocation(pathOrID, critID, projectRoot string) CriterionInvocation {
	inv := CriterionInvocation{
		CriterionID: critID,
		Dir:         projectRoot,
	}
	cleanPath := strings.TrimSpace(pathOrID)
	if cleanPath == "" || goTestTarget(cleanPath, projectRoot) {
		inv.Command = buildDefaultCommand(pathOrID, critID, projectRoot)
		return inv
	}
	resolved := resolvePathOrIDCommand(cleanPath, projectRoot)
	if resolved.err != "" {
		inv.Command = cleanPath
		inv.ResolutionError = resolved.err
		return inv
	}
	inv.RunnerArgs = append([]string(nil), resolved.argv...)
	inv.Args = append(append([]string(nil), resolved.argv...), critID)
	inv.Command = formatCommand(inv.Args)
	inv.DirectExecution = true
	inv.RunnerExecutable = resolved.runner
	return inv
}

func buildDefaultCommand(pathOrID, critID, projectRoot string) string {
	cleanPath := strings.TrimSpace(pathOrID)
	if cleanPath == "" {
		return fmt.Sprintf("echo 'unbound test case for %s: path_or_id is empty' >&2; exit 1", critID)
	}

	testFilter := ""
	if idx := strings.Index(cleanPath, "_test.go:"); idx != -1 {
		testFilter = cleanPath[idx+len("_test.go:"):]
		cleanPath = cleanPath[:idx+len("_test.go")]
	}

	// If it looks like a go test file or package
	// Check if path is a typical Go package directory
	isGoPkg := strings.HasPrefix(cleanPath, "pkg/") || strings.HasPrefix(cleanPath, "cmd/") || strings.HasPrefix(cleanPath, "internal/")
	if strings.HasSuffix(cleanPath, "_test.go") {
		pkgDir := filepath.Dir(cleanPath)
		if !strings.HasPrefix(pkgDir, "./") && !filepath.IsAbs(pkgDir) {
			pkgDir = "./" + pkgDir
		}
		fullPath := cleanPath
		if !filepath.IsAbs(fullPath) && projectRoot != "" {
			fullPath = filepath.Join(projectRoot, cleanPath)
		}
		if _, statErr := fileutil.Stat(fullPath); statErr != nil {
			base := filepath.Base(cleanPath)
			if _, statBaseErr := fileutil.Stat(base); statBaseErr == nil {
				fullPath = base
			}
		}
		if _, statErr := fileutil.Stat(filepath.Clean(fullPath)); statErr != nil {
			return fmt.Sprintf("echo 'missing test file for %s' >&2; exit 1", critID)
		}
		if testFilter != "" {
			return fmt.Sprintf("go test -v %s -run '^%s$'", pkgDir, testFilter)
		}
		if data, err := fileutil.ReadFile(filepath.Clean(fullPath)); err == nil { //nolint:gosec // test file discovery within verified paths
			var funcs []string
			lines := strings.Split(string(data), "\n")
			for _, l := range lines {
				l = strings.TrimSpace(l)
				if strings.HasPrefix(l, "func Test") {
					idx := strings.Index(l, "(")
					if idx != -1 {
						fn := strings.TrimSpace(l[5:idx])
						if fn != "" {
							funcs = append(funcs, fn)
						}
					}
				}
			}
			if len(funcs) > 0 {
				return fmt.Sprintf("go test -v %s -run '^(%s)'", pkgDir, strings.Join(funcs, "|"))
			}
		}
		return fmt.Sprintf("go test -v %s", pkgDir)
	}

	if strings.HasSuffix(cleanPath, ".go") || strings.Contains(cleanPath, "/...") || isGoPkg {
		pkgDir := cleanPath
		if strings.HasSuffix(cleanPath, ".go") {
			pkgDir = filepath.Dir(cleanPath)
		}
		if !strings.HasPrefix(pkgDir, "./") && !filepath.IsAbs(pkgDir) {
			pkgDir = "./" + pkgDir
		}
		return fmt.Sprintf("go test -v %s", pkgDir)
	}

	// If it is an executable script or file
	fullPath := cleanPath
	if !filepath.IsAbs(fullPath) && projectRoot != "" {
		fullPath = filepath.Join(projectRoot, cleanPath)
	}
	if _, err := fileutil.Stat(fullPath); err == nil {
		if strings.HasSuffix(cleanPath, ".sh") {
			return fmt.Sprintf("bash %s %s", cleanPath, critID)
		}
		return fmt.Sprintf("%s %s", cleanPath, critID)
	}

	// Otherwise treat as a raw shell command
	return cleanPath
}

// resolveRunnerScript determines if a path points to an executable script file (not a Go package/test).
func resolveRunnerScript(pathOrID, projectRoot string) (string, bool) {
	cleanPath := strings.TrimSpace(pathOrID)
	if cleanPath == "" {
		return "", false
	}
	// Go tests and packages are handled through go test, not as standalone script runners
	if strings.HasSuffix(cleanPath, "_test.go") || strings.HasSuffix(cleanPath, ".go") ||
		strings.Contains(cleanPath, "/...") || strings.HasPrefix(cleanPath, "pkg/") ||
		strings.HasPrefix(cleanPath, "cmd/") || strings.HasPrefix(cleanPath, "internal/") {
		return "", false
	}

	fullPath := cleanPath
	if !filepath.IsAbs(fullPath) && projectRoot != "" {
		fullPath = filepath.Join(projectRoot, cleanPath)
	}
	if info, err := fileutil.Stat(fullPath); err == nil && !info.IsDir() {
		return cleanPath, true
	}
	base := filepath.Base(cleanPath)
	if info, err := fileutil.Stat(base); err == nil && !info.IsDir() {
		return cleanPath, true
	}
	return "", false
}

// resolveRunnerFromCmd extracts runner script path from a command like "bash scripts/test.sh CRIT-1" or "scripts/test.sh CRIT-1".
func resolveRunnerFromCmd(cmdStr, critID, projectRoot string) (string, bool) {
	cmdStr = strings.TrimSpace(cmdStr)
	if !strings.HasSuffix(cmdStr, critID) {
		return "", false
	}
	candidate := strings.TrimSpace(strings.TrimSuffix(cmdStr, critID))
	candidate = strings.TrimPrefix(candidate, "bash ")
	candidate = strings.TrimPrefix(candidate, "sh ")
	candidate = strings.TrimSpace(candidate)
	return resolveRunnerScript(candidate, projectRoot)
}

// BuildBatchCommand constructs a batch execution command for a shared runner script and criterion IDs.
func BuildBatchCommand(runner string, critIDs []string) string {
	cleanPath := strings.TrimSpace(runner)
	args := strings.Join(critIDs, " ")
	if strings.HasPrefix(cleanPath, "bash ") || strings.HasPrefix(cleanPath, "sh ") {
		return fmt.Sprintf("%s %s", cleanPath, args)
	}
	if strings.HasSuffix(cleanPath, ".sh") {
		return fmt.Sprintf("bash %s %s", cleanPath, args)
	}
	return fmt.Sprintf("%s %s", cleanPath, args)
}

func batchCommandFor(batch invocationBatch, critIDs []string) string {
	if len(batch.invocations) > 0 && batch.invocations[0].DirectExecution && len(batch.invocations[0].RunnerArgs) > 0 {
		args := append(append([]string(nil), batch.invocations[0].RunnerArgs...), critIDs...)
		return formatCommand(args)
	}
	return BuildBatchCommand(batch.runner, critIDs)
}

func batchArgsFor(batch invocationBatch, critIDs []string) []string {
	if len(batch.invocations) == 0 || !batch.invocations[0].DirectExecution || len(batch.invocations[0].RunnerArgs) == 0 {
		return nil
	}
	return append(append([]string(nil), batch.invocations[0].RunnerArgs...), critIDs...)
}

func getRunnerExecutable(inv CriterionInvocation, projectRoot string) string {
	if inv.ResolutionError != "" {
		return ""
	}
	if inv.RunnerExecutable != "" {
		return inv.RunnerExecutable
	}
	if r, ok := resolveRunnerFromCmd(inv.Command, inv.CriterionID, projectRoot); ok {
		return r
	}
	return ""
}

type invocationBatch struct {
	runner      string
	invocations []CriterionInvocation
}

func groupInvocations(invocations []CriterionInvocation, projectRoot string) []invocationBatch {
	var batches []invocationBatch
	if len(invocations) == 0 {
		return batches
	}

	runnerIndex := make(map[string]int)

	for _, inv := range invocations {
		runner := getRunnerExecutable(inv, projectRoot)
		if runner == "" {
			batches = append(batches, invocationBatch{
				runner:      "",
				invocations: []CriterionInvocation{inv},
			})
			continue
		}

		idx, exists := runnerIndex[runner]
		if exists {
			batches[idx].invocations = append(batches[idx].invocations, inv)
		} else {
			runnerIndex[runner] = len(batches)
			batches = append(batches, invocationBatch{
				runner:      runner,
				invocations: []CriterionInvocation{inv},
			})
		}
	}
	return batches
}

func resolveTestCaseEvidenceGrade(testCase map[string]any) (string, error) {
	raw := strings.TrimSpace(objects.GetString(testCase, objects.FieldKeyEvidenceGrade))
	if raw == "" {
		return string(objects.EvidenceGradeExecuted), nil
	}
	parsed, err := objects.ParseEvidenceGrade(raw)
	if err != nil {
		return "", err
	}
	return string(parsed), nil
}

func markCriterionComplete(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID, critID string,
) error {
	return markCriterionCompleteWithGrade(ctx, secCtx, sp, projectRoot, testCaseID, critID, "")
}

func markCriterionCompleteWithGrade(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID, critID, evidenceGrade string,
) error {
	trustedCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.WithAllowCoreObjectDelete(ctx), "test_runner green catalyst verified transition")
	critObj, readErr := sp.Read(ctx, secCtx, critID)
	if readErr != nil || critObj == nil {
		return readErr
	}
	minGrade := strings.TrimSpace(objects.GetString(critObj, objects.FieldKeyMinEvidenceGrade))
	if minGrade != "" {
		ok, gradeErr := objects.MeetsMinimumEvidenceGrade(evidenceGrade, minGrade)
		if !ok {
			if gradeErr != nil {
				return gradeErr
			}
			return fmt.Errorf("criterion %s requires minimum evidence grade %q, got %q", critID, minGrade, evidenceGrade)
		}
	}
	currentCritStatus, _ := critObj[objects.FieldKeyStatus].(string)
	if currentCritStatus == objects.ObjectStatusComplete || currentCritStatus == objects.ObjectStatusArchived {
		if currentCritStatus == objects.ObjectStatusComplete {
			resolveCriterionDisparityInterrupt(projectRoot, testCaseID, critID)
		}
		return nil
	}
	updates := map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}
	if strings.TrimSpace(evidenceGrade) != "" {
		updates[objects.FieldKeyEvidenceGrade] = strings.TrimSpace(evidenceGrade)
	}
	if updateErr := sp.Update(trustedCtx, secCtx, critID, updates); updateErr != nil {
		return updateErr
	}
	resolveCriterionDisparityInterrupt(projectRoot, testCaseID, critID)
	if wal, walErr := lifecycle.GetOrCreateLifecycleWAL(projectRoot); walErr == nil && wal != nil {
		if appErr := lifecycle.AppendCriterionSatisfied(wal, critID, map[string]string{
			"test_case_id": testCaseID,
		}); appErr != nil {
			logging.LogSwallowedError(appErr)
		}
		if syncErr := wal.Sync(); syncErr != nil {
			logging.LogSwallowedError(syncErr)
		}
	}
	return nil
}

func resolveCriterionDisparityInterrupt(projectRoot, testCaseID, critID string) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(critID) == "" {
		return
	}
	reason := fmt.Sprintf("test_runner_verified:%s", strings.TrimSpace(testCaseID))
	if err := qa.ResolveDisparityInterrupt(projectRoot, critID, reason); err != nil {
		logging.LogSwallowedError(err)
	}
}

func emitCriterionCompletionShockwaves(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	projectRoot string,
	passedCritIDs []string,
) {
	if len(passedCritIDs) == 0 {
		return
	}
	getStorage := func(string) (storage.ObjectStorageProvider, bool) {
		return sp, true
	}
	seen := make(map[string]struct{}, len(passedCritIDs))
	for _, critID := range passedCritIDs {
		if critID == "" {
			continue
		}
		if _, ok := seen[critID]; ok {
			continue
		}
		seen[critID] = struct{}{}
		lifecycle.TryEmitForTestCasesContainingCriterion(ctx, projectRoot, critID, getStorage)
		lifecycle.TryEmitForMilestonesContainingCriterion(ctx, projectRoot, critID, getStorage)
		lifecycle.TryEmitForBacklogItemsContainingCriterion(ctx, projectRoot, critID, getStorage)
	}
}

func captureTestRunRollbackSnapshot(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID string,
	testCase map[string]any,
) {
	if projectRoot == "" || sp == nil || testCase == nil {
		return
	}
	seen := make(map[string]struct{})
	var refs []rollback.ObjectRef
	addRef := func(kind, id string) {
		normalized, added := uniqueRollbackRefID(seen, id)
		if !added {
			return
		}
		refs = append(refs, rollback.ObjectRef{Kind: kind, ID: normalized})
	}

	addRef(objects.KindTestCase, testCaseID)
	for _, cid := range lifecycle.StringRefsFromAny(testCase[objects.FieldKeyCriteriaRefs]) {
		addRef(objects.KindCriteria, cid)
	}
	for _, rid := range lifecycle.StringRefsFromAny(testCase[objects.FieldKeyRequirementRefs]) {
		addRef(objects.KindRequirement, rid)
		if reqObj, err := sp.Read(ctx, secCtx, rid); err == nil && reqObj != nil {
			for _, gid := range lifecycle.StringRefsFromAny(reqObj[objects.FieldKeyGoalRefs]) {
				addRef(objects.KindGoal, gid)
			}
		}
	}

	states := make([]rollback.ObjectState, 0, len(refs))
	for _, ref := range refs {
		obj, err := sp.Read(ctx, secCtx, ref.ID)
		if err != nil || obj == nil {
			continue
		}
		states = append(states, rollback.ObjectState{
			Kind:  ref.Kind,
			ID:    ref.ID,
			State: obj,
		})
	}
	if len(states) == 0 {
		return
	}
	scopeID := objects.KindTestCase + ":" + testCaseID + ":run"
	if _, err := rollback.Capture(projectRoot, rollback.ScopeTypeLifecycle, scopeID, func() ([]rollback.ObjectState, error) {
		return states, nil
	}); err != nil {
		logging.LogSwallowedError(err)
		return
	}
	if retErr := rollback.Retain(projectRoot); retErr != nil {
		logging.LogSwallowedError(retErr)
	}
}

func subprocessBaseEnv() []string {
	return []string{
		"ZQK_JOB_ID=kernel-testrunner",
		"ZQK_ALLOW_FOREGROUND_GO_TEST=1",
		"ZQK_TEST_ALLOW_FOREGROUND_GO_TEST=1",
		zqkenv.AllowForegroundGoTest().Name() + "=1",
		zqkenv.InTest().Name() + "=1",
	}
}

func startSubprocessWithFallback(
	ctx context.Context,
	inv CriterionInvocation,
	shell, tmpDir string,
	stdoutBuf, stderrBuf *bytes.Buffer,
) (*exec.Cmd, error) {
	buildCmd := func(useShellFallback bool) *exec.Cmd {
		var c *exec.Cmd
		switch {
		case !useShellFallback && inv.DirectExecution && len(inv.Args) > 0:
			c = execwrap.CommandContext(ctx, inv.Args[0], inv.Args[1:]...)
		case useShellFallback:
			c = execwrap.CommandContext(ctx, shell, "-c", formatCommand(inv.Args))
		default:
			c = execwrap.CommandContext(ctx, shell, "-c", inv.Command)
		}
		if inv.Dir != "" {
			c.Dir = inv.Dir
		}
		setupIsolatedCommandEnv(c, tmpDir, subprocessBaseEnv(), inv.Env)
		c.Stdout, c.Stderr = stdoutBuf, stderrBuf
		return c
	}

	cmd := buildCmd(false)
	err := cmd.Start()
	if err != nil && inv.DirectExecution && len(inv.Args) > 0 && isExecFormatError(err) {
		// Executable text without a shebang was previously run by the shell.
		// Quote every argument so the fallback cannot interpret shell syntax.
		cmd = buildCmd(true)
		err = cmd.Start()
	}
	return cmd, err
}

func startSubprocessWatchdogs(ctx context.Context, pgid int, done <-chan struct{}) func() {
	goroutinelabels.NewGoroutine("testrunner.signal_teardown", "teardown process group on context cancellation").StartSimple(func() {
		select {
		case <-ctx.Done():
			if err := killProcessGroup(pgid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
				logging.LogSwallowedError(err)
			}
			time.Sleep(50 * time.Millisecond)
			if err := killProcessGroup(pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				logging.LogSwallowedError(err)
			}
		case <-done:
		}
	})

	activityTicker := time.NewTicker(time.Second)
	goroutinelabels.NewGoroutine("testrunner.activity_ticker", "keep process watchdog alive during test execution").StartSimple(func() {
		for {
			select {
			case <-activityTicker.C:
				process.TouchMeaningfulActivity()
			case <-done:
				return
			}
		}
	})
	return activityTicker.Stop
}

// ExecuteSubprocess executes a test invocation in an isolated subprocess with PGID and TMPDIR sandboxing.
func ExecuteSubprocess(ctx context.Context, inv CriterionInvocation) CriterionRunResult {
	start := time.Now()
	res := CriterionRunResult{
		CriterionID: inv.CriterionID,
		Command:     inv.Command,
	}

	if inv.ResolutionError != "" {
		res.Duration = time.Since(start)
		res.ExitCode = 1
		res.Error = inv.ResolutionError
		res.Passed = false
		return res
	}

	shell := zqkenv.OSShell().Get()
	if shell == "" {
		shell = "sh"
	}

	// Provision ephemeral TMPDIR and configure PGID isolation and sandbox environment
	tmpDir, cleanup := createEphemeralTmpDir("zqk-testcase-")
	defer cleanup()

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd, err := startSubprocessWithFallback(ctx, inv, shell, tmpDir, &stdoutBuf, &stderrBuf)
	if err != nil {
		res.Duration = time.Since(start)
		res.ExitCode = 1
		res.Error = fmt.Sprintf("path_or_id command %q failed to start: %v", inv.Command, err)
		res.Passed = false
		return res
	}

	// BLI-TESTCASE-SANDBOX-PGID-001: Recursive Signal Teardown (SIGTERM -> SIGKILL) on context cancellation
	done := make(chan struct{})
	defer close(done)
	stopWatchdogs := startSubprocessWatchdogs(ctx, -cmd.Process.Pid, done)
	defer stopWatchdogs()

	waitErr := cmd.Wait()
	res.Duration = time.Since(start)
	res.Stdout = stdoutBuf.String()
	res.Stderr = stderrBuf.String()

	if waitErr != nil {
		res.ExitCode = 1
		res.Error = waitErr.Error()
		if exitErr, ok := waitErr.(interface{ ExitCode() int }); ok {
			res.ExitCode = exitErr.ExitCode()
		}
		res.Passed = false
	} else {
		res.ExitCode = 0
		res.Passed = true
	}

	return res
}

// RunTestCase executes all criteria tests for a test_case and triggers state machine transitions.
func RunTestCase(
	ctx context.Context,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID string,
	opts RunOptions,
) (*TestRunResult, error) {
	if sp == nil {
		return nil, errfmt.Errorf("storage provider is required")
	}
	if testCaseID == "" {
		return nil, errfmt.Errorf("test_case id is required")
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	testCase, err := sp.Read(ctx, secCtx, testCaseID)
	if err != nil || testCase == nil {
		return nil, errfmt.Newf("failed to read test_case %s", testCaseID).Wrap(err)
	}

	title, _ := testCase[objects.FieldKeyTitle].(string)
	pathOrID, _ := testCase[objects.FieldKeyPathOrID].(string)

	invocations, err := ResolveInvocations(testCase, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to resolve test invocations for %s", testCaseID).Wrap(err)
	}

	// Filter criteria if requested
	invocations = filterInvocationsByCriteria(invocations, opts.CriteriaFilter)

	evidenceGrade, gradeErr := resolveTestCaseEvidenceGrade(testCase)
	if gradeErr != nil {
		return nil, gradeErr
	}

	result := &TestRunResult{
		TestCaseID:    testCaseID,
		TestCaseTitle: title,
		PathOrID:      pathOrID,
		TotalCriteria: len(invocations),
		EvidenceGrade: evidenceGrade,
	}

	if opts.DryRun {
		return buildDryRunResult(result, invocations, projectRoot, opts), nil
	}

	// Ensure test_case is in active or metrics_captured state
	tcStatus, _ := testCase[objects.FieldKeyStatus].(string)
	if tcStatus == objects.ObjectStatusOriginated || tcStatus == objects.ObjectStatusDraft {
		testCase[objects.FieldKeyStatus] = objects.ObjectStatusActive
		if err := sp.Update(pkgctx.WithLifecycleBreakGlass(ctx, "test runner active activation"), secCtx, testCaseID, testCase); err != nil {
			logging.LogSwallowedError(err)
		} else {
			tcStatus = objects.ObjectStatusActive
		}
	}

	// Capture rollback snapshot before mutating criteria / test_case / requirement / goal state.
	captureTestRunRollbackSnapshot(ctx, secCtx, sp, projectRoot, testCaseID, testCase)

	// Reconcile remaining_open_count against actual non-terminal criteria before execution so
	// demoted or newly added criteria never leave a stale 0 count.
	if seedErr := lifecycle.SeedRemainingOpenCountFromMembers(ctx, sp, testCaseID, true); seedErr != nil {
		logging.LogSwallowedError(seedErr)
	}

	batches := groupInvocations(invocations, projectRoot)
	perTestTimeout := opts.Timeout
	if perTestTimeout <= 0 {
		perTestTimeout = 5 * time.Minute
	}

	passedCritIDs := executeTestBatches(ctx, secCtx, sp, projectRoot, testCaseID, batches, perTestTimeout, opts, result)

	// Emit shockwaves only after all criteria in this run have finished evaluating.
	emitCriterionCompletionShockwaves(ctx, sp, projectRoot, passedCritIDs)

	switch {
	case result.PassedCriteria == result.TotalCriteria && result.TotalCriteria > 0:
		result.Status = "passed"
	case result.PassedCriteria > 0:
		result.Status = "partial"
	default:
		result.Status = "failed"
	}

	finalizeTestCaseCompletion(ctx, secCtx, sp, projectRoot, testCaseID, tcStatus, testCase, result)

	logger := logging.GetLoggerFromProfile("system")
	logging.Fluent(logger).Info(fmt.Sprintf(
		"Test runner finished for %s: %d/%d criteria passed (test_case complete=%v, req complete=%v)",
		testCaseID, result.PassedCriteria, result.TotalCriteria, result.TestCaseCompleted, result.RequirementCompleted,
	)).Log()

	return result, nil
}

func filterInvocationsByCriteria(invocations []CriterionInvocation, criteriaFilter []string) []CriterionInvocation {
	if len(criteriaFilter) == 0 {
		return invocations
	}
	filterMap := make(map[string]bool, len(criteriaFilter))
	for _, f := range criteriaFilter {
		filterMap[strings.ToUpper(strings.TrimSpace(f))] = true
	}
	var filtered []CriterionInvocation
	for _, inv := range invocations {
		if filterMap[strings.ToUpper(inv.CriterionID)] {
			filtered = append(filtered, inv)
		}
	}
	return filtered
}

func buildDryRunResult(result *TestRunResult, invocations []CriterionInvocation, projectRoot string, opts RunOptions) *TestRunResult {
	batches := groupInvocations(invocations, projectRoot)
	for _, batch := range batches {
		isBatchCandidate := len(batch.invocations) > 1 && batch.runner != "" && !opts.NoBatch
		if isBatchCandidate {
			critIDs := make([]string, len(batch.invocations))
			for i, inv := range batch.invocations {
				critIDs[i] = inv.CriterionID
			}
			batchCmd := batchCommandFor(batch, critIDs)
			result.BatchedExecution = true
			for _, inv := range batch.invocations {
				result.CriteriaResults = append(result.CriteriaResults, CriterionRunResult{
					CriterionID: inv.CriterionID,
					Command:     batchCmd,
					Passed:      false,
					Batched:     true,
				})
			}
			continue
		}
		for _, inv := range batch.invocations {
			result.CriteriaResults = append(result.CriteriaResults, CriterionRunResult{
				CriterionID: inv.CriterionID,
				Command:     inv.Command,
				Passed:      false,
				Error:       inv.ResolutionError,
			})
		}
	}
	result.Status = "planned"
	return result
}

func executeTestBatches(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID string,
	batches []invocationBatch,
	perTestTimeout time.Duration,
	opts RunOptions,
	result *TestRunResult,
) []string {
	var passedCritIDs []string
	for _, batch := range batches {
		isBatchCandidate := len(batch.invocations) > 1 && batch.runner != "" && !opts.NoBatch
		if isBatchCandidate {
			if batchPassed, batchPassedIDs := runBatchInvocation(ctx, secCtx, sp, projectRoot, testCaseID, batch, perTestTimeout, result); batchPassed {
				passedCritIDs = append(passedCritIDs, batchPassedIDs...)
				continue
			}
		}

		// Isolated single-criterion execution (standalone invocations or fallback)
		for _, inv := range batch.invocations {
			subCtx, cancel := context.WithTimeout(ctx, perTestTimeout)
			runRes := ExecuteSubprocess(subCtx, inv)
			cancel()
			runRes.EvidenceGrade = result.EvidenceGrade
			result.CriteriaResults = append(result.CriteriaResults, runRes)

			if runRes.Passed {
				result.PassedCriteria++
				if err := markCriterionCompleteWithGrade(ctx, secCtx, sp, projectRoot, testCaseID, inv.CriterionID, result.EvidenceGrade); err != nil {
					runRes.Passed = false
					runRes.Error = fmt.Sprintf("failed to update criterion status: %v", err)
					result.CriteriaResults[len(result.CriteriaResults)-1] = runRes
					result.PassedCriteria--
					result.FailedCriteria++
				} else {
					passedCritIDs = append(passedCritIDs, inv.CriterionID)
				}
			} else {
				result.FailedCriteria++
			}
		}
	}
	return passedCritIDs
}

func runBatchInvocation(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID string,
	batch invocationBatch,
	perTestTimeout time.Duration,
	result *TestRunResult,
) (bool, []string) {
	critIDs := make([]string, len(batch.invocations))
	for i, inv := range batch.invocations {
		critIDs[i] = inv.CriterionID
	}
	batchCmd := batchCommandFor(batch, critIDs)
	batchInv := CriterionInvocation{
		CriterionID:      strings.Join(critIDs, ","),
		Command:          batchCmd,
		RunnerExecutable: batch.runner,
		Dir:              batch.invocations[0].Dir,
		DirectExecution:  batch.invocations[0].DirectExecution,
		Args:             batchArgsFor(batch, critIDs),
		Env: append(batch.invocations[0].Env,
			"ZQK_TEST_BATCH=1",
			fmt.Sprintf("ZQK_TEST_CRITERIA=%s", strings.Join(critIDs, " ")),
		),
	}

	subCtx, cancel := context.WithTimeout(ctx, perTestTimeout)
	batchRes := ExecuteSubprocess(subCtx, batchInv)
	cancel()

	if batchRes.Passed {
		result.BatchedExecution = true
		var passedCritIDs []string
		for _, inv := range batch.invocations {
			cr := CriterionRunResult{
				CriterionID:   inv.CriterionID,
				Command:       batchCmd,
				Passed:        true,
				ExitCode:      batchRes.ExitCode,
				Stdout:        batchRes.Stdout,
				Stderr:        batchRes.Stderr,
				Duration:      batchRes.Duration,
				Batched:       true,
				EvidenceGrade: result.EvidenceGrade,
			}
			result.CriteriaResults = append(result.CriteriaResults, cr)
			result.PassedCriteria++
			if err := markCriterionCompleteWithGrade(ctx, secCtx, sp, projectRoot, testCaseID, inv.CriterionID, result.EvidenceGrade); err != nil {
				cr.Passed = false
				cr.Error = fmt.Sprintf("failed to update criterion status: %v", err)
				result.CriteriaResults[len(result.CriteriaResults)-1] = cr
				result.PassedCriteria--
				result.FailedCriteria++
			} else {
				passedCritIDs = append(passedCritIDs, inv.CriterionID)
			}
		}
		return true, passedCritIDs
	}

	// Batch runner failed -> graceful fallback to isolated single-criterion execution
	result.BatchedExecution = true
	result.FallbackTriggered = true
	result.FallbackExitCode = batchRes.ExitCode
	logger := logging.GetLoggerFromProfile("system")
	logging.Fluent(logger).Warn(fmt.Sprintf(
		"Batch criteria execution failed for runner %s (exit code %d); falling back to isolated single-criterion execution",
		batch.runner, batchRes.ExitCode,
	)).Log()
	return false, nil
}

func finalizeTestCaseCompletion(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	projectRoot, testCaseID, tcStatus string,
	testCase map[string]any,
	result *TestRunResult,
) {
	afterTC, readErr := sp.Read(ctx, secCtx, testCaseID)
	if readErr == nil && afterTC != nil {
		afterStatus, _ := afterTC[objects.FieldKeyStatus].(string)
		openCount, totalCrit, allCriteriaTerminal := lifecycle.EvaluateTestCaseCriteriaProgress(ctx, sp, afterTC)
		if remVal, ok := afterTC[objects.FieldKeyRemainingOpenCount]; ok {
			if remInt, okInt := lifecycle.CoerceNonNegInt(remVal); okInt {
				result.RemainingOpenCount = remInt
			} else {
				result.RemainingOpenCount = openCount
			}
		} else {
			result.RemainingOpenCount = openCount
		}
		if !allCriteriaTerminal && result.RemainingOpenCount == 0 && openCount > 0 {
			result.RemainingOpenCount = openCount
		}
		if afterStatus != objects.ObjectStatusComplete &&
			afterStatus != objects.ObjectStatusArchived &&
			result.FailedCriteria == 0 &&
			result.PassedCriteria > 0 &&
			allCriteriaTerminal &&
			totalCrit > 0 &&
			result.RemainingOpenCount == 0 {
			trustedCtx := pkgctx.WithLifecycleBreakGlass(pkgctx.WithAllowCoreObjectDelete(ctx), "test_runner all criteria passed and remaining count drained")
			updates := map[string]any{
				objects.FieldKeyStatus:             objects.ObjectStatusComplete,
				objects.FieldKeyRemainingOpenCount: 0,
			}
			if strings.TrimSpace(result.EvidenceGrade) != "" && strings.TrimSpace(objects.GetString(afterTC, objects.FieldKeyEvidenceGrade)) == "" {
				updates[objects.FieldKeyEvidenceGrade] = result.EvidenceGrade
			}
			if uErr := sp.Update(trustedCtx, secCtx, testCaseID, updates); uErr == nil {
				afterStatus = objects.ObjectStatusComplete
				afterTC[objects.FieldKeyStatus] = objects.ObjectStatusComplete
			}
		}
		result.TestCaseCompleted = (afterStatus == objects.ObjectStatusComplete && allCriteriaTerminal && result.FailedCriteria == 0)
	}

	reqRefs := lifecycle.StringRefsFromAny(testCase[objects.FieldKeyRequirementRefs])
	if len(reqRefs) > 0 {
		if result.TestCaseCompleted && afterTC != nil {
			lifecycle.ApplyDependencyRefEvents(ctx, logging.NewEventLogger(ctx), sp, projectRoot, objects.KindTestCase, testCaseID, tcStatus, objects.ObjectStatusComplete, afterTC)
		}
		reqObj, rErr := sp.Read(ctx, secCtx, reqRefs[0])
		if rErr == nil && reqObj != nil {
			reqStatus, _ := reqObj[objects.FieldKeyStatus].(string)
			result.RequirementCompleted = (reqStatus == objects.ObjectStatusComplete)
		}
	}
}

// createEphemeralTmpDir creates a temporary directory with the given prefix and returns its path and a cleanup function.
func createEphemeralTmpDir(prefix string) (string, func()) {
	tmpDir, err := fileutil.MkdirTemp("", prefix)
	if err != nil {
		return "", func() {}
	}
	return tmpDir, func() {
		if rmErr := fileutil.RemoveAll(tmpDir); rmErr != nil && !fileutil.IsNotExist(rmErr) {
			logging.LogSwallowedError(rmErr)
		}
	}
}

// setupIsolatedCommandEnv configures PGID isolation and standard sandbox environment on cmd.
func setupIsolatedCommandEnv(cmd *exec.Cmd, tmpDir string, baseEnv []string, extraEnv []string) {
	setCommandProcessGroup(cmd)
	cmd.Env = os.Environ()
	if len(baseEnv) > 0 {
		cmd.Env = append(cmd.Env, baseEnv...)
	}
	if os.Getenv("DEVELOPER_DIR") == "" {
		if _, err := fileutil.Stat("/Library/Developer/CommandLineTools"); err == nil {
			cmd.Env = append(cmd.Env, "DEVELOPER_DIR=/Library/Developer/CommandLineTools")
		}
	}
	if tmpDir != "" {
		cmd.Env = append(cmd.Env,
			"TMPDIR="+tmpDir,
			"TEMP="+tmpDir,
			"TMP="+tmpDir,
		)
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}
}

func uniqueRollbackRefID(seen map[string]struct{}, id string) (string, bool) {
	normalized := strings.TrimSpace(id)
	_, added := strutil.AppendUniqueTrimmed(nil, seen, id)
	return normalized, added
}
