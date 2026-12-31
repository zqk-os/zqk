package test

import (
	"path"
	"strings"

	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testrunner"
)

// testRunHealthSource tags health.jsonl lines written by `zqk test run` (vs scheduler test-bundle jobs).
const testRunHealthSource = "zqk_test_run"

// testRunHealthCommandPrefix stays canonical regardless of the executable name so health fingerprints are
// stable across rebranded binaries.
const testRunHealthCommandPrefix = "zqk test run "

// testRunHealthCommand is the canonical command string whose fingerprint identifies a test case's health
// timeline, so repeated runs of the same test case supersede each other in `zqk convergence measure`.
func testRunHealthCommand(tcID string) string {
	return testRunHealthCommandPrefix + strings.TrimSpace(tcID)
}

func extractPackageDirFromPathOrID(pathOrID string) string {
	s := strings.TrimSpace(pathOrID)
	if s == "" || strings.ContainsAny(s, " \t\n\"'") {
		return ""
	}
	if idx := strings.IndexByte(s, ':'); idx > 0 {
		s = s[:idx]
	}
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimSuffix(s, "/...")
	s = strings.TrimSuffix(s, "...")
	if strings.HasSuffix(s, ".go") {
		s = path.Dir(s)
	}
	s = strings.TrimSuffix(s, "/")
	if s == "." || s == "" {
		return ""
	}
	return s
}

// buildTestRunHealthEntry maps one executed test case onto the test-health/health.jsonl line shape that
// `zqk convergence measure` and `zqk scheduler test-failures health` read.
func buildTestRunHealthEntry(tcID string, result *testrunner.TestRunResult) map[string]any {
	rerun := testRunHealthCommand(tcID)
	event, outcome := schedpkg.JobLogEventCompleted, "pass"
	var suggested, failedCriteria []string
	if result.Status != "passed" {
		event, outcome = schedpkg.JobLogEventFailed, "test_fail"
		suggested = []string{rerun}
		for _, cr := range result.CriteriaResults {
			if !cr.Passed {
				failedCriteria = append(failedCriteria, cr.CriterionID)
			}
		}
	}
	failed := result.TotalCriteria - result.PassedCriteria
	if failed < 0 {
		failed = 0
	}
	pkgDir := extractPackageDirFromPathOrID(result.PathOrID)
	entry := schedpkg.BuildTestHealthEntry(tcID, event, outcome, failed,
		schedpkg.FingerprintTestCommand(rerun), suggested, pkgDir, "", failedCriteria)
	entry["source"] = testRunHealthSource
	entry["test_case_id"] = tcID
	return entry
}

// recordTestRunHealth appends one health.jsonl line for an executed (non dry-run) test case.
func recordTestRunHealth(projectRoot, tcID string, result *testrunner.TestRunResult) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(tcID) == "" || result == nil {
		return
	}
	schedpkg.AppendTestHealthEvent(projectRoot, tcID, buildTestRunHealthEntry(tcID, result))
}
