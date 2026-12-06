package gotestparse

import (
	"strings"
	"testing"
)

func TestParseGoTestOutput_HandlesLargeLinesOver64KiB(t *testing.T) {
	hugeLogLine := "    big_payload: " + strings.Repeat("x", 128*1024)
	output := strings.Join([]string{
		"=== RUN   TestBigOutput",
		hugeLogLine,
		"--- PASS: TestBigOutput (0.12s)",
		"=== RUN   TestAfterBig",
		"--- FAIL: TestAfterBig (0.05s)",
		"    after_test.go:10: boom",
		"FAIL",
	}, "\n")

	summary, err := ParseGoTestOutput(output)
	if err != nil {
		t.Fatalf("ParseGoTestOutput failed on >64KiB line: %v", err)
	}
	if summary.PassedCount != 1 || summary.FailedCount != 1 {
		t.Fatalf("expected 1 pass and 1 fail, got pass=%d fail=%d", summary.PassedCount, summary.FailedCount)
	}
	if len(summary.FailedTestList) != 1 || summary.FailedTestList[0].TestName != "TestAfterBig" {
		t.Fatalf("expected TestAfterBig in FailedTestList, got %+v", summary.FailedTestList)
	}
}
