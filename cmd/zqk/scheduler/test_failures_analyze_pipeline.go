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
	"github.com/zqk-os/zqk/pkg/gotestparse"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nildecode"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	schedpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/id_generation"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqktime"
)

const pipelineKindTestFailureAnalysis = "test_failures_analyze"

type testFailureAnalysisPayload struct {
	cmd                  *cobra.Command
	cliCtx               *cli.Context
	projectRoot          string
	cutoffTime           time.Time
	minFailures          int
	failureRateThreshold float64
	createItems          bool

	// intermediate data
	logLines           []string
	failureStats       map[string]*TestFailureStats
	persistentFailures []*TestFailureStats

	outputBuf strings.Builder
}

func analyzeTestFailuresViaPipeline(cliCtx *cli.Context, cmd *cobra.Command) error {
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	pctx := &pipeline.Context{
		Ctx:     pkgctx.NewSystemContext(),
		Outcome: make(map[string]any),
	}

	pl := pipeline.NewBuilder(pipelineKindTestFailureAnalysis, logger).
		WithProfile(string(pkgctx.ProfileSystem)).
		AddStage("INGEST", stageIngestTestFailures).
		AddStage("COLLECT_LOGS", stageCollectLogs).
		AddStage("ANALYZE_FAILURES", stageAnalyzeFailures).
		AddStage("CREATE_BACKLOG_ITEMS", stageCreateBacklogItems).
		AddStage("FINALIZE", stageFinalizeOutput).
		Build()

	payload := &testFailureAnalysisPayload{
		cmd:          cmd,
		cliCtx:       cliCtx,
		failureStats: make(map[string]*TestFailureStats),
	}

	_, err := pl.Run(pctx, payload)
	if err != nil {
		return err
	}
	return nil
}

func stageIngestTestFailures(stageCtx *pipeline.Context, p any) (any, error) {
	stageCtx.Outcome[pipeline.OutcomeKeyIngestStageStarted] = true
	payload, ok := nildecode.DecodeNonNilPayload[*testFailureAnalysisPayload](p)
	if !ok {
		return nil, errfmt.Errorf("expected *testFailureAnalysisPayload")
	}

	projectRoot, err := resolveSchedulerProjectRoot(payload.cmd)
	if err != nil {
		return nil, err
	}
	payload.projectRoot = projectRoot

	var flags optionalFlagReader
	sinceStr := flags.String(payload.cmd, "since")
	payload.minFailures = flags.Int(payload.cmd, "min-failures")
	payload.failureRateThreshold = flags.Float64(payload.cmd, "failure-rate")
	payload.createItems = flags.Bool(payload.cmd, "create-backlog-items")
	if err := flags.Err(); err != nil {
		return nil, err
	}

	sinceStr = strings.TrimSpace(sinceStr)
	var since time.Duration
	if strings.HasSuffix(sinceStr, "d") {
		daysStr := strings.TrimSuffix(sinceStr, "d")
		var days int
		if _, err := fmt.Sscanf(daysStr, "%d", &days); err != nil {
			return nil, errfmt.Errorf("invalid duration %q: %w", sinceStr, err)
		}
		since = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		since, err = time.ParseDuration(sinceStr)
		if err != nil {
			return nil, errfmt.Errorf("invalid duration %q: %w", sinceStr, err)
		}
	}
	payload.cutoffTime = time.Now().Add(-since)

	return payload, nil
}

func stageCollectLogs(stageCtx *pipeline.Context, p any) (any, error) {
	payload := p.(*testFailureAnalysisPayload)

	// We collect raw file content into logLines for parsing
	callbackLogsDir := filepath.Join(payload.projectRoot, paths.ProjectDataDir, "callbacks")
	if err := walkLogFileLines(callbackLogsDir, payload.cutoffTime, []string{".log", ".jsonl"}, func(line string) {
		payload.logLines = append(payload.logLines, line)
	}); err != nil {
		logging.LogSwallowedError(err)
	}

	schedulerLogsDir := filepath.Join(payload.projectRoot, paths.ProjectDataDir, paths.LogsDir, paths.SchedulerJobLogsSubdir)
	if err := walkLogFileLines(schedulerLogsDir, payload.cutoffTime, []string{".log"}, func(line string) {
		payload.logLines = append(payload.logLines, line)
	}); err != nil {
		logging.LogSwallowedError(err)
	}

	stageCtx.Outcome["lines_collected"] = len(payload.logLines)
	return payload, nil
}

func recordTestFailureStat(statsMap map[string]*TestFailureStats, pkg, testName string, timestamp time.Time, errMsg string) {
	pkg = strings.TrimPrefix(pkg, "github.com/zqk-os/zqk/")
	if !strings.HasPrefix(pkg, "./") {
		pkg = "./" + pkg
	}
	key := fmt.Sprintf("%s.%s", pkg, testName)
	if stats, exists := statsMap[key]; exists {
		stats.FailureCount++
		if timestamp.Before(stats.FirstSeen) {
			stats.FirstSeen = timestamp
		}
		if timestamp.After(stats.LastSeen) {
			stats.LastSeen = timestamp
		}
		if errMsg != emptyValue {
			stats.ErrorMessages = append(stats.ErrorMessages, errMsg)
		}
		return
	}
	var errorMsgs []string
	if errMsg != emptyValue {
		errorMsgs = []string{errMsg}
	}
	statsMap[key] = &TestFailureStats{
		TestName:      testName,
		PackagePath:   pkg,
		FailureCount:  1,
		FirstSeen:     timestamp,
		LastSeen:      timestamp,
		ErrorMessages: errorMsgs,
	}
}

func ingestCallbackTestFailures(entry map[string]any, timestamp time.Time, statsMap map[string]*TestFailureStats) {
	testFailures, ok := entry["test_failures"].([]any)
	if !ok {
		return
	}
	for _, failure := range testFailures {
		failureStr, ok := failure.(string)
		if !ok {
			continue
		}
		parts := strings.Split(failureStr, ".")
		if len(parts) < 2 {
			continue
		}
		pkg := strings.Join(parts[:len(parts)-1], ".")
		testName := parts[len(parts)-1]
		recordTestFailureStat(statsMap, pkg, testName, timestamp, emptyValue)
	}
}

func parseGoTestFailuresFromExecLogEntry(entry map[string]any) []gotestparse.TestResult {
	if !strings.Contains(objects.GetString(entry, objects.FieldKeyCommand), "go test") {
		return nil
	}
	stderr := objects.GetString(entry, "stderr")
	if stderr == emptyValue {
		return nil
	}
	summary, err := gotestparse.ParseGoTestOutput(stderr)
	if err != nil || summary.FailedCount <= 0 {
		return nil
	}
	return summary.FailedTestList
}

func ingestSchedulerExecTestFailures(entry map[string]any, timestamp time.Time, statsMap map[string]*TestFailureStats) {
	for _, test := range parseGoTestFailuresFromExecLogEntry(entry) {
		recordTestFailureStat(statsMap, test.PackagePath, test.TestName, timestamp, test.Error)
	}
}

func stageAnalyzeFailures(stageCtx *pipeline.Context, p any) (any, error) {
	payload := p.(*testFailureAnalysisPayload)

	for _, line := range payload.logLines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}

		eventType, _ := entry[objects.FieldKeyEventType].(string)
		if eventType != schedulerStateFailed && eventType != schedulerStateError {
			continue
		}

		timestampStr, _ := entry["timestamp"].(string)
		var timestamp time.Time
		if timestampStr != emptyValue {
			if t, err := time.Parse(time.RFC3339, timestampStr); err == nil {
				timestamp = t
			}
		}
		if timestamp.IsZero() {
			timestamp = time.Now() // Fallback
		}

		ingestCallbackTestFailures(entry, timestamp, payload.failureStats)
		ingestSchedulerExecTestFailures(entry, timestamp, payload.failureStats)
	}

	for _, stats := range payload.failureStats {
		if stats.FailureCount >= payload.minFailures {
			timeSpan := stats.LastSeen.Sub(stats.FirstSeen)
			if timeSpan > 0 {
				estimatedRuns := int(timeSpan.Hours()/24) + stats.FailureCount
				stats.TotalRuns = estimatedRuns
				stats.FailureRate = float64(stats.FailureCount) / float64(estimatedRuns)
			} else {
				stats.TotalRuns = stats.FailureCount
				stats.FailureRate = 1.0
			}
		}
	}

	for _, stats := range payload.failureStats {
		if stats.FailureCount >= payload.minFailures && stats.FailureRate >= payload.failureRateThreshold {
			payload.persistentFailures = append(payload.persistentFailures, stats)
		}
	}

	sort.Slice(payload.persistentFailures, func(i, j int) bool {
		return payload.persistentFailures[i].FailureCount > payload.persistentFailures[j].FailureCount
	})

	stageCtx.Outcome["persistent_failures_count"] = len(payload.persistentFailures)
	return payload, nil
}

func existingBacklogItemIDForTestFailure(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	storageProvider storagepkg.ObjectStorageProvider,
	stats *TestFailureStats,
) (any, bool) {
	filter := storagepkg.ListFilter{
		Kind: objects.KindBacklogItem,
		Filters: map[string]any{
			objects.FieldKeyTitle: map[string]any{
				"$contains": stats.TestName,
			},
		},
		Limit: 10,
	}
	existing, err := storageProvider.List(ctx, secCtx, pkgctx.GetStorageContext(), filter)
	if err != nil || len(existing.Objects) == 0 {
		return nil, false
	}
	for _, obj := range existing.Objects {
		title, _ := obj[objects.FieldKeyTitle].(string)
		if strings.Contains(title, stats.TestName) && strings.Contains(title, stats.PackagePath) {
			return obj[objects.FieldKeyID], true
		}
	}
	return nil, false
}

func buildPersistentTestFailureBacklogItem(backlogID string, stats *TestFailureStats) map[string]any {
	description := fmt.Sprintf(`Test %s.%s is failing persistently.

**Failure Statistics:**
- Failure Count: %d
- Estimated Failure Rate: %.1f%%
- First Seen: %s
- Last Seen: %s
- Time Span: %s

**Package:** %s
**Test:** %s

This test has been failing consistently and requires investigation and fixes.`,
		stats.PackagePath, stats.TestName,
		stats.FailureCount,
		stats.FailureRate*100,
		stats.FirstSeen.Format(time.RFC3339),
		stats.LastSeen.Format(time.RFC3339),
		stats.LastSeen.Sub(stats.FirstSeen).String(),
		stats.PackagePath,
		stats.TestName)

	if len(stats.ErrorMessages) > 0 {
		description += "\n\n**Recent Error Messages:**\n"
		uniqueErrors := make(map[string]bool)
		for _, errMsg := range stats.ErrorMessages {
			errorPreview := errMsg
			if runes := []rune(errorPreview); len(runes) > 200 {
				errorPreview = string(runes[:200]) + "..."
			}
			if !uniqueErrors[errorPreview] {
				description += fmt.Sprintf("- %s\n", errorPreview)
				uniqueErrors[errorPreview] = true
				if len(uniqueErrors) >= 3 {
					break
				}
			}
		}
	}

	return map[string]any{
		objects.FieldKeyID:            backlogID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyStatus:        objects.ObjectStatusExploring,
		objects.FieldKeyCategory:      "Quality Assurance",
		objects.FieldKeyTitle:         fmt.Sprintf("Fix Persistent Test Failure: %s.%s", stats.PackagePath, stats.TestName),
		objects.FieldKeyDescription:   description,
		objects.FieldKeyTags:          []string{"test-failure", "quality", "automated"},
		objects.FieldKeyCreatedAt:     zqktime.NowRFC3339UTC(),
		objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyUpdatedAt:     zqktime.NowRFC3339UTC(),
		objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		objects.FieldKeyOriginProject: "zqk",
		objects.FieldKeyOriginSystem:  "zqk",
		objects.FieldKeySourceType:    "internal",
	}
}

func stageCreateBacklogItems(stageCtx *pipeline.Context, p any) (any, error) {
	payload := p.(*testFailureAnalysisPayload)

	if len(payload.persistentFailures) == 0 {
		payload.outputBuf.WriteString(strutil.GlyphSuccessEmoji + " No persistent test failures found that meet criteria.\n")
		fmt.Fprintf(&payload.outputBuf, "   Criteria: ≥%d failures, ≥%.0f%% failure rate\n", payload.minFailures, payload.failureRateThreshold*100)
		return payload, nil
	}

	fmt.Fprintf(&payload.outputBuf, "📊 Found %d persistent test failure(s) meeting criteria:\n\n", len(payload.persistentFailures))
	fmt.Fprintf(&payload.outputBuf, "   Criteria: ≥%d failures, ≥%.0f%% failure rate\n\n", payload.minFailures, payload.failureRateThreshold*100)

	ctx := pkgctx.NewSystemContext()
	storageProvider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(ctx, payload.projectRoot)
	if err != nil {
		return nil, err
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	secCtx := pkgctx.NewSystemSecurityContext()

	idValidator := validation.NewIDValidator(payload.projectRoot)
	if err := idValidator.LoadPatterns(); err != nil {
		return nil, errfmt.Newf("failed to load ID patterns").Wrap(err)
	}
	idGenerator := id_generation.NewGenerator(idValidator, payload.projectRoot)

	createdCount := 0
	for _, stats := range payload.persistentFailures {
		if existingID, exists := existingBacklogItemIDForTestFailure(ctx, secCtx, storageProvider, stats); exists {
			fmt.Fprintf(&payload.outputBuf, "⏭️  Skipping %s.%s (backlog item already exists: %s)\n",
				stats.PackagePath, stats.TestName, existingID)
			continue
		}

		strategyConfig := id_generation.StrategyConfig{Strategy: "sequential"}
		backlogID, err := idGenerator.GenerateNextID(ctx, objects.KindBacklogItem, strategyConfig)
		if err != nil {
			schedpkg.SLog(logger).Warn("Failed to generate backlog item ID").TestName(stats.TestName).WithError(err).Log()
			continue
		}

		backlogItem := buildPersistentTestFailureBacklogItem(backlogID, stats)
		if payload.createItems {
			if err := storageProvider.Create(ctx, secCtx, backlogItem); err != nil {
				schedpkg.SLog(logger).Warn("Failed to create backlog item").TestName(stats.TestName).ObjectID(backlogID).WithError(err).Log()
				fmt.Fprintf(&payload.outputBuf, strutil.GlyphFailureEmoji+" Failed to create backlog item for %s.%s: %v\n", stats.PackagePath, stats.TestName, err)
				continue
			}
			fmt.Fprintf(&payload.outputBuf, strutil.GlyphSuccessEmoji+" Created backlog item %s for %s.%s (%d failures, %.1f%% rate)\n", backlogID, stats.PackagePath, stats.TestName, stats.FailureCount, stats.FailureRate*100)
			createdCount++
		} else {
			fmt.Fprintf(&payload.outputBuf, "📝 Would create backlog item for %s.%s (%d failures, %.1f%% rate)\n", stats.PackagePath, stats.TestName, stats.FailureCount, stats.FailureRate*100)
		}
	}

	if !payload.createItems {
		payload.outputBuf.WriteString("\n💡 This was a dry-run. Use --create-backlog-items to actually create backlog items.\n")
	} else {
		fmt.Fprintf(&payload.outputBuf, "\n"+strutil.GlyphSuccessEmoji+" Created %d backlog item(s) for persistent test failures.\n", createdCount)
	}

	return payload, nil
}

func stageFinalizeOutput(stageCtx *pipeline.Context, p any) (any, error) {
	payload := p.(*testFailureAnalysisPayload)
	return payload, cli.WriteOutput(payload.cmd, []byte(payload.outputBuf.String()))
}
