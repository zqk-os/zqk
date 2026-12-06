package gotestparse

import (
	"strings"
	"testing"
)

func TestParseGoTestOutput_EdgeRaceDottedAndEOFBranches(t *testing.T) {
	t.Parallel()

	// 1. Dotted package.TestName across FAIL/PASS/SKIP, failure block flushed at EOF,
	// and unterminated WARNING: DATA RACE block at EOF with currentTest != nil.
	output := strings.Join([]string{
		"=== RUN   pkg.sub.TestFailRace",
		"--- PASS: pkg.sub.TestPassed (0.12s)",
		"--- SKIP: pkg.sub.TestSkipped (0.00s)",
		"--- FAIL: pkg.sub.TestFailRace (0.05s)",
		"    failure detail line 1",
		"WARNING: DATA RACE",
		"Write at 0x00c000010000 by goroutine 7:",
	}, "\n")

	summary, err := ParseGoTestOutput(output)
	if err != nil {
		t.Fatalf("ParseGoTestOutput: %v", err)
	}
	if summary.TotalTests != 3 || summary.PassedCount != 1 || summary.FailedCount != 1 || summary.SkippedCount != 1 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if !summary.HasDataRace || summary.DataRaceCount != 1 {
		t.Fatalf("expected 1 unterminated EOF data race incident, got %+v", summary)
	}
	if summary.FailedTestList[0].PackagePath != "pkg.sub" || summary.FailedTestList[0].TestName != "TestFailRace" {
		t.Errorf("unexpected dotted failed test split: %+v", summary.FailedTestList[0])
	}
	if !strings.Contains(summary.FailedTestList[0].Error, "failure detail line 1") {
		t.Errorf("expected EOF-flushed failure details, got %q", summary.FailedTestList[0].Error)
	}
	names := summary.GetFailedTestNames()
	if len(names) != 1 || names[0] != "pkg.sub.TestFailRace" {
		t.Errorf("expected [pkg.sub.TestFailRace], got %v", names)
	}
	byPkg := summary.GetFailedTestsByPackage()
	if len(byPkg["pkg.sub"]) != 1 {
		t.Errorf("expected 1 failed test under pkg.sub, got %+v", byPkg)
	}

	// 2. Terminated WARNING: DATA RACE block occurring after a FAIL line (currentTest != nil)
	// and Found N data race(s) line.
	raceAfterFail := strings.Join([]string{
		"=== RUN   TestAfterFailRace",
		"--- FAIL: TestAfterFailRace (0.02s)",
		"WARNING: DATA RACE",
		"Read at 0x00c000010000 by goroutine 8:",
		"==================",
		"Found 1 data race(s)",
		"FAIL",
	}, "\n")
	s2, err := ParseGoTestOutput(raceAfterFail)
	if err != nil {
		t.Fatalf("ParseGoTestOutput raceAfterFail: %v", err)
	}
	if !s2.HasDataRace || s2.DataRaceCount != 1 {
		t.Fatalf("expected 1 terminated data race incident, got %+v", s2)
	}

	// 3. Scanner error (line exceeding bufio.MaxScanTokenSize = 64 KiB).
	hugeLine := strings.Repeat("a", 70*1024)
	if _, err := ParseGoTestOutput(hugeLine); err == nil {
		t.Error("expected scanner error on >64KiB line")
	}

	// 4. applyPackageResultLineFallback nil guard and "--- " skip line.
	applyPackageResultLineFallback(nil, "ok  github.com/zqk-os/zqk/pkg/x  0.01s")
	fallbackSummary := &TestRunSummary{}
	applyPackageResultLineFallback(fallbackSummary, "--- some marker\nok  github.com/zqk-os/zqk/pkg/x  (cached)\nFAIL  github.com/zqk-os/zqk/pkg/y  0.02s\n")
	if fallbackSummary.PassedCount != 1 || fallbackSummary.FailedCount != 1 || fallbackSummary.TotalTests != 2 {
		t.Errorf("unexpected fallback counts: %+v", fallbackSummary)
	}
}
