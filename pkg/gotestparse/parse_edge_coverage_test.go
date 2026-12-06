package gotestparse

import (
	"strings"
	"testing"
)

func TestParseGoTestOutput_EdgeBranches(t *testing.T) {
	t.Parallel()

	t.Run("DottedPackagePassFailSkipAndGrouping", func(t *testing.T) {
		t.Parallel()
		out := strings.Join([]string{
			"=== RUN   pkg.alpha.TestAlphaPass",
			"--- PASS: pkg.alpha.TestAlphaPass (0.12s)",
			"=== RUN   pkg.beta.TestBetaSkip",
			"--- SKIP: pkg.beta.TestBetaSkip (0.00s)",
			"=== RUN   pkg.gamma.TestGammaFail",
			"--- FAIL: pkg.gamma.TestGammaFail (0.03s)",
			"    gamma_test.go:19: assertion failed",
			"=== RUN   pkg.delta.TestDeltaEOF",
			"--- FAIL: pkg.delta.TestDeltaEOF (0.01s)",
			"    delta_test.go:7: trailing failure at EOF",
		}, "\n")

		summary, err := ParseGoTestOutput(out)
		if err != nil {
			t.Fatalf("ParseGoTestOutput: %v", err)
		}
		if summary.PassedCount != 1 || summary.SkippedCount != 1 || summary.FailedCount != 2 {
			t.Fatalf("unexpected counts: passed=%d skipped=%d failed=%d",
				summary.PassedCount, summary.SkippedCount, summary.FailedCount)
		}
		if summary.PassedTestList[0].PackagePath != "pkg.alpha" || summary.PassedTestList[0].TestName != "TestAlphaPass" {
			t.Fatalf("unexpected passed entry: %+v", summary.PassedTestList[0])
		}
		if summary.SkippedTestList[0].PackagePath != "pkg.beta" || summary.SkippedTestList[0].TestName != "TestBetaSkip" {
			t.Fatalf("unexpected skipped entry: %+v", summary.SkippedTestList[0])
		}
		failedNames := summary.GetFailedTestNames()
		if len(failedNames) != 2 || failedNames[0] != "pkg.gamma.TestGammaFail" || failedNames[1] != "pkg.delta.TestDeltaEOF" {
			t.Fatalf("unexpected failed names: %#v", failedNames)
		}
		byPkg := summary.GetFailedTestsByPackage()
		if len(byPkg["pkg.gamma"]) != 1 || len(byPkg["pkg.delta"]) != 1 {
			t.Fatalf("unexpected GetFailedTestsByPackage: %#v", byPkg)
		}
		if !strings.Contains(summary.FailedTestList[1].Error, "trailing failure at EOF") {
			t.Fatalf("expected EOF failure lines captured, got %q", summary.FailedTestList[1].Error)
		}
	})

	t.Run("RaceBlockDuringActiveFailureAndTruncatedRaceAtEOF", func(t *testing.T) {
		t.Parallel()
		out := strings.Join([]string{
			"=== RUN   TestRaceAfterFail",
			"--- FAIL: TestRaceAfterFail (0.01s)",
			"    race_test.go:10: failed first",
			"==================",
			"WARNING: DATA RACE",
			"Write at 0x00c00010 by goroutine 9:",
			"  pkg/x.Write()",
			"==================",
			"=== RUN   TestTruncatedRaceEOF",
			"WARNING: DATA RACE",
			"Read at 0x00c00020 by goroutine 11:",
		}, "\n")

		summary, err := ParseGoTestOutput(out)
		if err != nil {
			t.Fatalf("ParseGoTestOutput: %v", err)
		}
		if !summary.HasDataRace || summary.DataRaceCount != 2 || len(summary.DataRaceIncidents) != 2 {
			t.Fatalf("expected 2 data race incidents, got has=%v count=%d len=%d",
				summary.HasDataRace, summary.DataRaceCount, len(summary.DataRaceIncidents))
		}
	})

	t.Run("PackageResultFallbackNilAndNoiseLines", func(t *testing.T) {
		t.Parallel()
		// Nil summary guard should be a safe no-op.
		applyPackageResultLineFallback(nil, "ok  example.com/p 0.01s\n")

		out := "\n--- unrelated header\nok  \texample.com/a\t0.02s\nFAIL\texample.com/b\t0.03s\n"
		summary, err := ParseGoTestOutput(out)
		if err != nil {
			t.Fatalf("ParseGoTestOutput: %v", err)
		}
		if summary.PassedCount != 1 || summary.FailedCount != 1 || summary.TotalTests != 2 {
			t.Fatalf("unexpected fallback counts: total=%d passed=%d failed=%d",
				summary.TotalTests, summary.PassedCount, summary.FailedCount)
		}
	})
}
