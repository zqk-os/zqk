package scheduler

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/gotestparse"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func listTestFailures(cliCtx *cli.Context, cmd *cobra.Command) error {
	cfg, err := parseTestFailuresFilterConfig(cliCtx, cmd)
	if err != nil {
		return err
	}

	var flags optionalFlagBag
	limit := flags.Int(cmd, "limit")
	if err := flags.Err(); err != nil {
		return err
	}

	// Find callback log files AND scheduler execution logs
	callbackLogsDir := filepath.Join(cfg.ProjectRoot, paths.ProjectDataDir, "callbacks")
	schedulerLogsDir := filepath.Join(cfg.ProjectRoot, paths.ProjectDataDir, paths.LogsDir, paths.SchedulerJobLogsSubdir)
	testBundlesEventsPath := filepath.Join(schedpkg.JobLogsTestBundlesDir(cfg.ProjectRoot), "health.jsonl")

	_, errCb := fileutil.Stat(callbackLogsDir)
	_, errSched := fileutil.Stat(schedulerLogsDir)
	_, errBundle := fileutil.Stat(testBundlesEventsPath)
	hasCallbackLogs := errCb == nil
	hasSchedulerLogs := errSched == nil
	hasTestBundlesEvents := errBundle == nil

	if !hasCallbackLogs && !hasSchedulerLogs && !hasTestBundlesEvents {
		if err := cli.WriteOutput(cmd, []byte("No test logs found. Run some tests first.\n")); err != nil {
			return errfmt.Newf("failed to write output").Wrap(err)
		}
		return nil
	}

	failuresByPackage := make(map[string][]string)
	totalFailures := 0

	if hasCallbackLogs {
		n, err := collectCallbackLogFailures(callbackLogsDir, cfg, failuresByPackage)
		if err != nil {
			return err
		}
		totalFailures += n
	}
	if hasSchedulerLogs {
		n, err := collectSchedulerExecutionLogFailures(schedulerLogsDir, cfg, failuresByPackage)
		if err != nil {
			return err
		}
		totalFailures += n
	}
	if hasTestBundlesEvents {
		if err := mergeTestBundleEventFailures(cfg.ProjectRoot, cfg.CutoffTime, cfg.PackageFilter, failuresByPackage, &totalFailures); err != nil {
			return err
		}
	}

	return writeTestFailuresSummary(cmd, failuresByPackage, totalFailures, limit)
}

func collectCallbackLogFailures(callbackLogsDir string, cfg *testFailuresFilterConfig, failuresByPackage map[string][]string) (int, error) {
	added := 0
	err := walkLogFileLines(callbackLogsDir, cfg.CutoffTime, []string{".log", ".jsonl"}, func(line string) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return
		}
		parseCallbackTestFailures(entry, cfg.PackageFilter, func(pkg, testName string) {
			fullTestName := fmt.Sprintf("%s.%s", pkg, testName)
			failuresByPackage[pkg] = append(failuresByPackage[pkg], fullTestName)
			added++
		})
	})
	if err != nil {
		return 0, errfmt.Newf("failed to scan callback logs").Wrap(err)
	}
	return added, nil
}

func collectSchedulerExecutionLogFailures(schedulerLogsDir string, cfg *testFailuresFilterConfig, failuresByPackage map[string][]string) (int, error) {
	added := 0
	err := walkLogFileLines(schedulerLogsDir, cfg.CutoffTime, []string{".log"}, func(line string) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return
		}
		if objects.GetString(entry, objects.FieldKeyEventType) != schedulerStateFailed {
			return
		}
		if !strings.Contains(objects.GetString(entry, objects.FieldKeyCommand), "go test") {
			return
		}
		stderr := objects.GetString(entry, "stderr")
		if stderr == emptyValue {
			return
		}
		summary, err := gotestparse.ParseGoTestOutput(stderr)
		if err != nil || summary.FailedCount <= 0 {
			return
		}
		for _, test := range summary.FailedTestList {
			pkg := test.PackagePath
			if cfg.PackageFilter != emptyValue && !strings.Contains(pkg, cfg.PackageFilter) {
				continue
			}
			pkg = strings.TrimPrefix(pkg, "github.com/zqk-os/zqk/")
			if !strings.HasPrefix(pkg, "./") {
				pkg = "./" + pkg
			}
			fullTestName := fmt.Sprintf("%s.%s", pkg, test.TestName)
			failuresByPackage[pkg] = append(failuresByPackage[pkg], fullTestName)
			added++
		}
	})
	if err != nil {
		return 0, errfmt.Newf("failed to scan scheduler logs").Wrap(err)
	}
	return added, nil
}

func writeTestFailuresSummary(cmd *cobra.Command, failuresByPackage map[string][]string, totalFailures, limit int) error {
	var buf strings.Builder
	if totalFailures == 0 {
		buf.WriteString("✅ No test failures found in recent runs.\n")
		return cli.WriteOutput(cmd, []byte(buf.String()))
	}

	fmt.Fprintf(&buf, "Found %d failing test(s) in %d package(s):\n\n", totalFailures, len(failuresByPackage))

	packages := make([]string, 0, len(failuresByPackage))
	for pkg := range failuresByPackage {
		packages = append(packages, pkg)
	}
	sort.Strings(packages)

	displayed := 0
	for _, pkg := range packages {
		failures := failuresByPackage[pkg]
		fmt.Fprintf(&buf, "📦 %s (%d failure(s))\n", pkg, len(failures))

		for _, failure := range failures {
			if displayed >= limit {
				fmt.Fprintf(&buf, "\n... and %d more (use --limit to see more)\n", totalFailures-displayed)
				return cli.WriteOutput(cmd, []byte(buf.String()))
			}
			fmt.Fprintf(&buf, "  ❌ %s\n", failure)
			displayed++
		}
		buf.WriteString("\n")
	}

	return cli.WriteOutput(cmd, []byte(buf.String()))
}
