package gotestparse

import (
	"testing"
)

func TestParseGoTestOutput_DottedNamesAndRaceBlocks(t *testing.T) {
	t.Parallel()

	output := `=== RUN   pkg.sub.TestPassDotted
--- PASS: pkg.sub.TestPassDotted (0.12s)
=== RUN   pkg.sub.TestSkipDotted
--- SKIP: pkg.sub.TestSkipDotted (0.00s)
=== RUN   pkg.sub.TestFailWithPriorRace
WARNING: DATA RACE
Write at 0x00c00001 by goroutine 7:
  pkg/foo.go:10
==================
--- FAIL: pkg.sub.TestFailWithPriorRace (0.05s)
    foo_test.go:12: failed after race
=== RUN   TestFailWithInlineRace
--- FAIL: TestFailWithInlineRace (0.03s)
    bar_test.go:20: inline failure
WARNING: DATA RACE
Read at 0x00c00002 by goroutine 8:
  pkg/bar.go:22
==================
FAIL
Found 2 data race(s)
ok  	github.com/zqk-os/zqk/pkg/gotestparse	0.25s
`
	summary, err := ParseGoTestOutput(output)
	if err != nil {
		t.Fatalf("ParseGoTestOutput: %v", err)
	}
	if summary.PassedCount != 1 || summary.SkippedCount != 1 || summary.FailedCount != 2 {
		t.Fatalf("unexpected counts: passed=%d skipped=%d failed=%d", summary.PassedCount, summary.SkippedCount, summary.FailedCount)
	}
	if summary.PassedTestList[0].PackagePath != "pkg.sub" || summary.PassedTestList[0].TestName != "TestPassDotted" {
		t.Fatalf("unexpected dotted pass split: %+v", summary.PassedTestList[0])
	}
	if summary.SkippedTestList[0].PackagePath != "pkg.sub" || summary.SkippedTestList[0].TestName != "TestSkipDotted" {
		t.Fatalf("unexpected dotted skip split: %+v", summary.SkippedTestList[0])
	}
	if summary.FailedTestList[0].PackagePath != "pkg.sub" || !summary.FailedTestList[0].HasDataRace {
		t.Fatalf("expected dotted failed test with data race: %+v", summary.FailedTestList[0])
	}
	if !summary.HasDataRace || summary.DataRaceCount < 2 {
		t.Fatalf("expected >=2 data race incidents, got %d (HasDataRace=%v)", summary.DataRaceCount, summary.HasDataRace)
	}
	if summary.Duration <= 0 {
		t.Fatalf("expected positive total duration, got %v", summary.Duration)
	}

	// Trailing unclosed race block and trailing failure lines at EOF.
	trailing := `=== RUN   TestTrailing
--- FAIL: TestTrailing (0.01s)
    trailing_test.go:9: boom
WARNING: DATA RACE
Write at 0x00c00003 by goroutine 9:
  pkg/baz.go:30
`
	summary2, err := ParseGoTestOutput(trailing)
	if err != nil {
		t.Fatalf("ParseGoTestOutput trailing: %v", err)
	}
	if !summary2.HasDataRace || summary2.FailedCount != 1 {
		t.Fatalf("expected trailing failure+race, got %+v", summary2)
	}
}
