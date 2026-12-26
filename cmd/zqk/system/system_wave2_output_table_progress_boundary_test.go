package system

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2SystemOutputTableHelpers_GroupSeparateAndSummaries(t *testing.T) {
	if w := getTerminalWidth(); w <= 0 {
		t.Fatalf("expected positive terminal width, got %d", w)
	}
	results := []CheckResult{
		{ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, FilePath: "g1.yaml", Issues: []Issue{{Tier: 1, Category: categoryIntegrity, Message: "Field title is required", FixCommand: "zqk fix"}}},
		{ObjectID: "GOAL-2", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 2, Category: "schema", Message: "status (Tier 2): invalid"}}},
		{ObjectID: "GOAL-3", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 3, Category: "info", Message: "plain msg"}}},
		{ObjectID: "GOAL-4", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 4, Category: "rec", Message: "hint"}}},
		{ObjectID: "GOAL-5", ObjectKind: objects.KindGoal, AutoFixed: []string{"repaired hash"}},
		{ObjectID: "AUD-1", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 1, Category: categoryRegistration, Message: "unregistered", FixCommand: "zqk sync"}}},
		{ObjectID: "AUD-2", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 2, Category: "warn", Message: "hash drift"}}},
		{ObjectID: "AUD-3", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 3, Category: "info", Message: "cache note"}}},
		{ObjectID: "AUD-4", ObjectKind: objects.KindAuditEvent},
	}
	t1, t2, t3, t4, clean := groupResultsByTier(results)
	grouped := &TierGroupedResults{Tier1: t1, Tier2: t2, Tier3: t3, Tier4: t4, Clean: clean}
	separatePublicAndInternal(grouped)
	if len(grouped.PublicTier1) != 1 || len(grouped.InternalTier1) != 1 {
		t.Fatalf("unexpected grouped tier1 split: pub=%d int=%d", len(grouped.PublicTier1), len(grouped.InternalTier1))
	}

	var buf strings.Builder
	writePublicSummary(&buf, grouped, false, 0)
	for tier := 1; tier <= 4; tier++ {
		writePublicSummary(&buf, grouped, true, tier)
		writeInternalSummary(&buf, grouped, true, tier)
	}
	writeInternalSummary(&buf, grouped, false, 0)
	if !strings.Contains(buf.String(), "Public Objects:") || !strings.Contains(buf.String(), "System Health (Internal Objects):") {
		t.Fatalf("missing expected summaries:\n%s", buf.String())
	}
	if extractFieldName("Field title: required") != "title" || extractFieldName("status (Tier 2): bad") != "status" || extractFieldName("plain") != "" {
		t.Fatal("unexpected extractFieldName results")
	}
}

func TestWave2SystemOutputTableHelpers_TierDetailsStatsResolutionAndAudit(t *testing.T) {
	// Build >10 PublicTier3 and >3 InternalTier1 to hit truncation/verbose branches
	grouped := &TierGroupedResults{
		PublicTier1:   []CheckResult{{ObjectID: "GOAL-1", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: categoryIntegrity, Message: "Field id bad", FixCommand: "zqk fix"}}}},
		PublicTier2:   []CheckResult{{ObjectID: "GOAL-2", ObjectKind: objects.KindGoal, FilePath: "g2.yaml", Issues: []Issue{{Tier: 2, Category: "schema", Message: "Field desc short", FixCommand: "zqk upd"}}}},
		InternalTier2: []CheckResult{{ObjectID: "AUD-2", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 2, Category: "warn", Message: "drift"}}}},
		InternalTier3: []CheckResult{{ObjectID: "AUD-3", ObjectKind: objects.KindAuditEvent, Issues: []Issue{{Tier: 3, Category: "info", Message: "note"}}}},
	}
	for i := 0; i < 12; i++ {
		grouped.PublicTier3 = append(grouped.PublicTier3, CheckResult{
			ObjectID: fmt.Sprintf("GOAL-I%d", i), ObjectKind: objects.KindGoal,
			Issues: []Issue{{Tier: 3, Category: "info", Message: "info msg"}},
		})
	}
	for i := 0; i < 4; i++ {
		grouped.InternalTier1 = append(grouped.InternalTier1, CheckResult{
			ObjectID: fmt.Sprintf("AUD-B%d", i), ObjectKind: objects.KindAuditEvent,
			Issues: []Issue{{Tier: 1, Category: categoryIntegrity, Message: "broken", FixCommand: "zqk fix"}},
		})
	}
	grouped.Tier1, grouped.Tier2, grouped.Tier3 = grouped.PublicTier1, grouped.PublicTier2, grouped.PublicTier3

	var buf strings.Builder
	ctxQuiet := cli.ContextForProjectRoot(t.TempDir())
	ctxQuiet.Verbose = false
	ctxVerbose := cli.ContextForProjectRoot(t.TempDir())
	ctxVerbose.Verbose = true
	writeTier1Details(&buf, grouped, 80, ctxQuiet)
	writeTier1Details(&buf, grouped, 80, ctxVerbose)
	writeTier2Details(&buf, grouped, 80)
	writeTier3Details(&buf, grouped, 80, ctxVerbose)
	writeDetailedStatistics(&buf, grouped.PublicTier1, grouped)
	autoResults := []CheckResult{{ObjectID: "GOAL-5", ObjectKind: objects.KindGoal, AutoFixed: []string{"repaired"}}}
	writeAutoFixedItems(&buf, autoResults, 80)
	writeResolutionSummary(&buf, nil, nil, 80)
	writeResolutionSummary(&buf, autoResults, &StaleCASCleanupResult{KindsRun: []string{"goal"}, FilesHandled: 2}, 80)
	writeAuditEventBufferStatus(&buf, 2, map[string]int{"hash_mismatch_fix": 2})

	out := buf.String()
	for _, want := range []string{"Tier 1: Blocking Issues", "Tier 2: Warnings", "more informational issues", "Detailed Statistics", "Auto-Fixed Issues", "Stale CAS cleanup", "Buffered events by type"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in output:\n%s", want, out)
		}
	}
}

func TestWave2SystemProgressDisplay_StatusBarCheckpointsAndStuck(t *testing.T) {
	if nextProgressSummaryCheckpoint(30, 0) != 25 || nextProgressSummaryCheckpoint(10, 0) != 0 || nextProgressSummaryCheckpoint(99, 99) != 0 {
		t.Fatal("unexpected nextProgressSummaryCheckpoint results")
	}
	if formatPendingQueueSummary(nil) != "" {
		t.Fatal("expected empty pending summary for nil")
	}
	many := make([]string, 35)
	for i := range many {
		many[i] = fmt.Sprintf("GOAL-%d", i)
	}
	if s := formatPendingQueueSummary(many); !strings.Contains(s, "and 5 more") {
		t.Fatalf("expected truncated pending summary, got %q", s)
	}

	// validationProgressStatus across all branches
	cases := []string{
		validationProgressStatus(false, false, true, 10, 10, 10, 2, 4, time.Second),
		validationProgressStatus(false, false, true, 5, 5, 10, 2, 4, time.Second),
		validationProgressStatus(true, true, false, 10, 10, 10, 0, 2, time.Second),
		validationProgressStatus(true, false, false, 10, 10, 10, 0, 2, time.Second),
		validationProgressStatus(true, false, true, 5, 5, 10, 2, 2, time.Second),
		validationProgressStatus(true, false, false, 5, 5, 10, 0, 2, time.Second),
		validationProgressStatus(true, false, true, 5, 5, 10, 0, 2, 2*time.Second),
		validationProgressStatus(true, false, true, 5, 5, 10, 0, 2, 10*time.Second),
		validationProgressStatus(true, false, true, 5, 5, 10, 0, 2, 20*time.Second),
	}
	for i, s := range cases {
		if strings.TrimSpace(s) == "" {
			t.Fatalf("case %d returned empty status", i)
		}
	}

	// writeValidationProgressLine + updateProgressDisplay + checkStuckCondition
	var stderr bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetErr(&stderr)
	vpc := &ValidationProgressContext{
		Cmd:              cmd,
		TotalTasks:       100,
		StartTime:        time.Now().Add(-2 * time.Second),
		LastProgressTime: time.Now(),
		LastPrintedTime:  time.Now().Add(-10 * time.Second),
		StuckTimeout:     time.Hour,
		Logger:           logging.GetLoggerFromProfile(systemProfileSystem),
	}
	writeValidationProgressLine(nil, 1, 0, false, 1, false)
	updateProgressDisplay(vpc, 100, 0, true, 100)               // skipped final snapshot without flush
	updateProgressDisplay(vpc, 50, 10, false, 50)               // printed
	updateProgressDisplay(vpc, 50, 10, false, 50)               // deduped (heartbeat not due)
	writeValidationProgressLine(vpc, 2500, 0, true, 2500, true) // >= 1000/s rate + flush
	if !strings.Contains(stderr.String(), "Progress:") || !strings.Contains(stderr.String(), "k/s") {
		t.Fatalf("expected formatted progress output, got %q", stderr.String())
	}

	// checkStuckCondition: progress advances, ForceComplete short-circuit, queue>0 stuck error
	if ok, err := checkStuckCondition(vpc, 10, 0, 5, 10); !ok || err != nil {
		t.Fatalf("expected progress not stuck: ok=%v err=%v", ok, err)
	}
	vpc.ForceComplete = true
	if ok, err := checkStuckCondition(vpc, 10, 0, 5, 10); !ok || err != nil {
		t.Fatalf("expected ForceComplete not stuck: ok=%v err=%v", ok, err)
	}
	vpc.ForceComplete = false
	vpc.LastProgressTime = time.Now().Add(-10 * time.Minute)
	if ok, err := checkStuckCondition(vpc, 10, 0, 5, 10); ok || err == nil {
		t.Fatalf("expected queue>0 stuck error, got ok=%v err=%v", ok, err)
	}
}

func TestWave2SystemProgressCompletion_TrailerMissingStateAndFailureIssues(t *testing.T) {
	// wave5BuildValidationFailureIssue across empty, timeout, integrity, generic
	if iss := wave5BuildValidationFailureIssue(""); iss.Tier != 1 || iss.Category != "validation_error" {
		t.Fatalf("unexpected empty failure issue: %+v", iss)
	}
	if iss := wave5BuildValidationFailureIssue("validation timeout after 30s"); iss.Tier != 3 || iss.Category != "validation_timeout" {
		t.Fatalf("unexpected timeout failure issue: %+v", iss)
	}
	if iss := wave5BuildValidationFailureIssue("Missing CAS file xyz"); iss.Tier != 1 || iss.Category != "integrity" {
		t.Fatalf("unexpected integrity failure issue: %+v", iss)
	}

	// enqueueOrPrintStderr + emitValidationFinishTrailer (nil, suppressed, verbose)
	var stderr bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetErr(&stderr)
	cmd.Flags().Bool(validationFlagVerbose, true, "")
	cmd.Flags().Bool(validationFlagAutoFixScheduler, false, "")
	cliCtx := cli.ContextForProjectRoot(t.TempDir())
	cliCtx.Profile = systemProfileSystem
	vpc := &ValidationProgressContext{
		Cmd:        cmd,
		Ctx:        cliCtx,
		TotalTasks: 2,
		Metrics:    validation.NewValidationMetrics(),
		StartTime:  time.Now().Add(-time.Second),
		Logger:     logging.GetLoggerFromProfile(systemProfileSystem),
		EnqueuedObjectInfo: map[string]struct{ Kind, FilePath string }{
			"GOAL-1": {Kind: objects.KindGoal, FilePath: "g1.yaml"},
			"AUD-1":  {Kind: objects.KindAuditEvent, FilePath: "a1.yaml"},
		},
	}
	enqueueOrPrintStderr(nil, "ignored", false)
	emitValidationFinishTrailer(nil, 2, 0)
	emitValidationFinishTrailer(vpc, 2, 1)
	if !vpc.SuppressProgress || !strings.Contains(stderr.String(), "Validation completed: 2/2 objects") {
		t.Fatalf("unexpected trailer output: %q", stderr.String())
	}
	// Missing-state check results: cacheable kind vs non-cacheable kind
	resGoal, missingGoal := wave5BuildMissingStateCheckResult(vpc, "GOAL-1")
	if !missingGoal || len(resGoal.Issues) != 1 || resGoal.Issues[0].Category != categoryCacheCoherence {
		t.Fatalf("expected cache coherence issue for missing GOAL-1, got missing=%v res=%+v", missingGoal, resGoal)
	}
	if resAud, missingAud := wave5BuildMissingStateCheckResult(vpc, "AUD-1"); missingAud || resAud.ObjectID != "AUD-1" {
		t.Fatalf("expected non-cacheable audit_event to skip missing issue, got missing=%v res=%+v", missingAud, resAud)
	}
	// wave5MaybeSubmitAutoFixBatch disabled and below-threshold paths
	wave5MaybeSubmitAutoFixBatch(vpc, vpc.Ctx.ProjectRoot, nil)
	if err := cmd.Flags().Set(validationFlagAutoFixScheduler, "true"); err != nil {
		t.Fatalf("set scheduler flag: %v", err)
	}
	wave5MaybeSubmitAutoFixBatch(vpc, vpc.Ctx.ProjectRoot, []CheckResult{resGoal})
	// emitValidationProgressEvents nil-storage no-op
	emitValidationProgressEvents(vpc, 1, 1, 0, 1)
	// maybeForceCompleteEmptyQueue guard paths
	past := time.Now().Add(-time.Minute)
	vpc.QueueEmptySince = &past
	maybeForceCompleteEmptyQueue(vpc, false, 1)
	maybeForceCompleteEmptyQueue(vpc, true, 2)
}
