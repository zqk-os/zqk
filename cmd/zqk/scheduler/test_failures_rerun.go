package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

func rerunTestFailures(cliCtx *cli.Context, cmd *cobra.Command) error {
	cfg, err := parseTestFailuresFilterConfig(cliCtx, cmd)
	if err != nil {
		return err
	}

	failuresByPackage, err := collectRerunFailuresByPackage(cfg)
	if err != nil {
		return err
	}

	if len(failuresByPackage) == 0 {
		msg := strutil.GlyphSuccessEmoji + " No failing tests found to re-run.\n"
		if err := cli.WriteOutput(cmd, []byte(msg)); err != nil {
			return errfmt.Newf("failed to write output").Wrap(err)
		}
		return nil
	}

	ctx := pkgctx.NewSystemContext()
	storageProvider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(ctx, cfg.ProjectRoot)
	if err != nil {
		return err
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	secCtx := pkgctx.NewSystemSecurityContext()
	jobIDs := scheduleRerunJobs(ctx, storageProvider, secCtx, logger, failuresByPackage)

	if len(jobIDs) > 0 && cfg.ProjectRoot != emptyValue {
		triggerQueue := schedpkg.NewJobTriggerQueue(cfg.ProjectRoot)
		if enqErr := triggerQueue.EnqueueTriggerRequests(jobIDs, ""); enqErr != nil {
			schedpkg.SLog(logger).Warn(paths.RewriteCanonicalCLIInvocations("Failed to enqueue trigger requests for rerun jobs; trigger them manually with 'zqk scheduler trigger <job-id>'")).
				WithError(enqErr).
				Int("job_count", len(jobIDs)).
				Log()
		}
	}

	return writeRerunSummary(cmd, failuresByPackage, jobIDs)
}

func collectRerunFailuresByPackage(cfg *testFailuresFilterConfig) (map[string][]string, error) {
	failuresByPackage := make(map[string][]string)

	callbackLogsDir := filepath.Join(cfg.ProjectRoot, paths.ProjectDataDir, "callbacks")
	testBundlesEventsPath := filepath.Join(schedpkg.JobLogsTestBundlesDir(cfg.ProjectRoot), "events.jsonl")
	_, errCallbacks := fileutil.Stat(callbackLogsDir)
	_, errBundles := fileutil.Stat(testBundlesEventsPath)
	if errCallbacks != nil && errBundles != nil {
		return nil, errfmt.Errorf("no callback logs or test-bundle events found. Run some tests first")
	}

	if errCallbacks == nil {
		walkErr := walkLogFileLines(callbackLogsDir, cfg.CutoffTime, []string{".log", ".jsonl"}, func(line string) {
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				return
			}
			parseCallbackTestFailures(entry, cfg.PackageFilter, func(pkg, testName string) {
				failuresByPackage[pkg] = append(failuresByPackage[pkg], testName)
			})
		})
		if walkErr != nil {
			return nil, errfmt.Newf("failed to scan callback logs").Wrap(walkErr)
		}
	}

	var extraTotal int
	if errBundles == nil {
		if err := mergeTestBundleEventFailures(cfg.ProjectRoot, cfg.CutoffTime, cfg.PackageFilter, failuresByPackage, &extraTotal); err != nil {
			return nil, err
		}
	}

	return failuresByPackage, nil
}

func scheduleRerunJobs(ctx context.Context, storageProvider storagepkg.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, logger logging.Logger, failuresByPackage map[string][]string) []string {
	jobIDs := []string{}
	for pkg, testNames := range failuresByPackage {
		uniqueTests := make(map[string]bool)
		for _, name := range testNames {
			uniqueTests[name] = true
		}

		testList := make([]string, 0, len(uniqueTests))
		for name := range uniqueTests {
			testList = append(testList, name)
		}

		pattern := strings.Join(testList, "|")
		if len(testList) > 1 {
			pattern = "^(" + pattern + ")$"
		} else {
			pattern = "^" + pattern + "$"
		}

		jobID := fmt.Sprintf(submitJobIDPrefix, time.Now().UnixNano())

		// Test timeout slightly under job max_runtime_seconds so go test exits with timeout message
		// before the run_wrapper kills the process (avoids orphaned zqk processes).
		const rerunJobMaxRuntimeSec = 1800
		const rerunTestTimeoutSec = rerunJobMaxRuntimeSec - 60

		nowRFC3339 := zqktime.NowRFC3339UTC()
		jobData := map[string]any{
			objects.FieldKeyID:                jobID,
			objects.FieldKeyKind:              schedulerKindJob,
			objects.FieldKeySchemaVersion:     objects.DefaultSchemaVersion,
			objects.FieldKeyStatus:            submitStatusActive,
			objects.FieldKeyJobType:           schedulerJobTypeRunWrapper,
			objects.FieldKeyTriggerType:       schedulerTriggerImmediate,
			objects.FieldKeyCategory:          "testing",
			objects.FieldKeyExecutionMode:     schedulerExecutionOneTime,
			objects.FieldKeyMaxRuntimeSeconds: rerunJobMaxRuntimeSec,
			objects.FieldKeyEnabled:           true,
			objects.FieldKeyTitle:             fmt.Sprintf("Re-run failing tests: %s", pkg),
			objects.FieldKeyDescription:       fmt.Sprintf("Re-running %d failing test(s) from %s", len(testList), pkg),
			objects.FieldKeyCommand:           "go",
			objects.FieldKeyCommandArgs: []string{
				"test",
				pkg,
				"-run",
				pattern,
				"-v",
				"-count=1",
				"-timeout",
				fmt.Sprintf("%ds", rerunTestTimeoutSec),
			},
			objects.FieldKeyRetryCount:        0,
			objects.FieldKeyRetryDelaySeconds: 5,
			objects.FieldKeyCreatedAt:         nowRFC3339,
			objects.FieldKeyCreatedBy:         pkgctx.SystemAccountID,
			objects.FieldKeyUpdatedAt:         nowRFC3339,
			objects.FieldKeyUpdatedBy:         pkgctx.SystemAccountID,
			objects.FieldKeyOriginProject:     submitOriginProject,
			objects.FieldKeyOriginSystem:      submitOriginSystem,
		}

		if err := storageProvider.Create(ctx, secCtx, jobData); err != nil {
			schedpkg.SLog(logger).Warn("Failed to create test rerun job").
				PackageName(pkg).
				WithError(err).
				Log()
			continue
		}

		jobIDs = append(jobIDs, jobID)
	}
	return jobIDs
}

func writeRerunSummary(cmd *cobra.Command, failuresByPackage map[string][]string, jobIDs []string) error {
	if len(jobIDs) == 0 {
		return nil
	}

	var outputBuf strings.Builder
	pkgList := make([]string, 0, len(failuresByPackage))
	for pkg := range failuresByPackage {
		pkgList = append(pkgList, pkg)
	}
	sort.Strings(pkgList)

	for i, pkg := range pkgList {
		if failures, ok := failuresByPackage[pkg]; ok && i < len(jobIDs) {
			fmt.Fprintf(&outputBuf, strutil.GlyphSuccessEmoji+" Scheduled re-run for %d test(s) in %s (job: %s)\n", len(failures), pkg, jobIDs[i])
		}
	}
	fmt.Fprintf(&outputBuf, "%s", paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("\n📋 Scheduled %d test job(s). Use 'zqk scheduler activity' to monitor progress.\n", len(jobIDs))))
	return cli.WriteOutput(cmd, []byte(outputBuf.String()))
}
