package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type systemWave2StorageContext = storage.StorageContext

type systemWave2StubStorage struct {
	storage.ObjectStorageProvider
	listCalled   bool
	readCalled   bool
	updateCalled bool
}

func (s *systemWave2StubStorage) List(_ context.Context, _ *storage.SecurityContext, _ *systemWave2StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	s.listCalled = true
	return &storage.QueryResult{}, nil
}

func (s *systemWave2StubStorage) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	s.readCalled = true
	return map[string]any{objects.FieldKeyID: id}, nil
}

func (s *systemWave2StubStorage) Update(_ context.Context, _ *storage.SecurityContext, _ string, _ map[string]any) error {
	s.updateCalled = true
	return nil
}

func (s *systemWave2StubStorage) Shutdown(_ context.Context) error {
	return nil
}

func buildWave2SampleCheckResults() []CheckResult {
	return []CheckResult{
		{ObjectID: "G-L0", ObjectKind: objects.KindGoal, Status: "active", Issues: []Issue{{Category: categoryIntegrity, Message: "hash mismatch for object G-L0", Tier: 1, AutoFixable: true}}},
		{ObjectID: "G-L0B", ObjectKind: objects.KindGoal, Status: "active", Issues: []Issue{{Category: categoryRegistration, Message: "hash mismatch for object G-L0B", Tier: 1}}},
		{ObjectID: "G-L1", ObjectKind: objects.KindGoal, Status: "active", Issues: []Issue{{Category: "schema", Message: "missing summary", Tier: 2, AutoFixable: true}}},
		{ObjectID: "G-L1B", ObjectKind: objects.KindGoal, Status: "active", Issues: []Issue{{Category: "style", Message: "tier 3 hint", Tier: 3}}},
		{ObjectID: "G-L1C", ObjectKind: objects.KindGoal, Status: "active", Issues: []Issue{{Category: "info", Message: "tier 4 note", Tier: 4}}},
		{ObjectID: "G-ERR", ObjectKind: objects.KindGoal, Status: "failed"},
		{ObjectID: "G-RDY1", ObjectKind: objects.KindGoal, Status: "active"},
		{ObjectID: "G-RDY2", ObjectKind: objects.KindGoal, Status: "approved"},
		{ObjectID: "G-RDY3", ObjectKind: objects.KindGoal, Status: "custom_ready"},
		{ObjectID: "G-DONE1", ObjectKind: objects.KindGoal, Status: "complete"},
		{ObjectID: "G-DONE2", ObjectKind: objects.KindGoal, Status: "archived"},
		{ObjectID: "G-DONE3", ObjectKind: objects.KindGoal, Status: "deprecated"},
		{ObjectID: "G-DONE4", ObjectKind: objects.KindGoal, Status: "rejected"},
		{ObjectID: "CFG-1", ObjectKind: objects.KindGoal, Status: ""},
		{ObjectID: "AI-1", ObjectKind: objects.KindAgentInstruction, Status: objects.ObjectStatusProposed},
	}
}

func TestWave2SystemCheckTableSummary_LayeredWriteAndFilter(t *testing.T) {
	cmd := &cobra.Command{Use: "check"}
	cmd.Flags().Bool("fast", true, "")
	cmd.Flags().Bool("include-ids", true, "")
	cmd.Flags().Bool("details", false, "")

	results := buildWave2SampleCheckResults()
	var buf strings.Builder
	writeLayeredSummary(&buf, results, cmd)
	out := buf.String()
	for _, want := range []string{"Layer 0", "Layer 1", "Layer 2", "Layer 3", "Static configurations", "Auto-fix"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in layered summary output:\n%s", want, out)
		}
	}

	// Empty summary covers empty-layer branches
	var emptyBuf strings.Builder
	writeLayeredSummary(&emptyBuf, nil, nil)
	if !strings.Contains(emptyBuf.String(), "No CAS or integrity blockers found") {
		t.Fatalf("unexpected empty layered summary:\n%s", emptyBuf.String())
	}

	// filterResultsByLayer across all 4 layers
	if len(filterResultsByLayer(results, 0)) < 2 {
		t.Fatal("expected at least 2 layer-0 results")
	}
	if len(filterResultsByLayer(results, 1)) < 3 {
		t.Fatal("expected at least 3 layer-1 results")
	}
	if len(filterResultsByLayer(results, 2)) == 0 {
		t.Fatal("expected non-empty layer-2 results")
	}
	if len(filterResultsByLayer(results, 3)) == 0 {
		t.Fatal("expected non-empty layer-3 results")
	}
}

func TestWave2SystemCheckTableSummary_WidthsMemoAndNormalize(t *testing.T) {
	memo := newKindStatusMemo()
	if memo.isTerminal("", "complete") || memo.isPreliminary("goal", "") {
		t.Fatal("empty kind/status must return false")
	}
	if _, ok := memo.preliminaryCASIssue(CheckResult{ObjectKind: objects.KindAgentInstruction, Status: objects.ObjectStatusProposed}); ok {
		t.Fatal("proposed agent_instruction must not be flagged as preliminary CAS issue")
	}
	// Cache hit path
	termFirst := memo.isTerminal(objects.KindGoal, "complete")
	termSecond := memo.isTerminal(objects.KindGoal, "complete")
	if termFirst != termSecond {
		t.Fatal("inconsistent memo.isTerminal cache result")
	}
	preFirst := memo.isPreliminary(objects.KindGoal, "draft")
	preSecond := memo.isPreliminary(objects.KindGoal, "draft")
	if preFirst != preSecond {
		t.Fatal("inconsistent memo.isPreliminary cache result")
	}

	// wave5EnsureErrorStatusIssue already-present vs newly added
	already := wave5EnsureErrorStatusIssue(CheckResult{Status: "error", Issues: []Issue{{Message: "status is error"}}})
	if len(already.Issues) != 1 {
		t.Fatalf("expected existing status issue preserved, got %d", len(already.Issues))
	}

	// wave5ResolveTableColumnWidths across all switch cases + renderTable + formatColumnHeader
	headerCases := [][]string{
		{"ColA", "ColB"},
		{"Issue", "Severity", "Kind"},
		{"Kind", "Ready Count", "Breakdown"},
		{"Kind", "Completed Count", "Breakdown"},
		{"Metric", "Value", "Notes"},
		{"Alpha", "Beta", "Gamma"},
		{"A", "B", "C", "D"},
	}
	for _, hdr := range headerCases {
		w := wave5ResolveTableColumnWidths(hdr, [][]string{{"12345678", "2", "3", "4"}})
		if len(w) != len(hdr) {
			t.Fatalf("width count mismatch for %v: %v", hdr, w)
		}
	}
	if renderTable([]string{"A", "B"}, nil) != "" || formatColumnHeader("") != "" || formatColumnHeader("test_col") != "Test col" {
		t.Fatal("unexpected renderTable/formatColumnHeader output")
	}

	// normalizeErrorMessage covers all 6 regexes
	rawMsg := "SCH-run-bundle-99 failed on " + strings.Repeat("a", 64) + ".yaml for object GOAL-123 at /Users/alice/repo/f.yaml (file modified 4m31s ago) hash fc4c134c51989081..."
	norm := normalizeErrorMessage(rawMsg)
	for _, want := range []string{"SCH-run-bundle-*", "<hash>.yaml", "object <id>", "<path>", "file modified <duration> ago", "<hash>..."} {
		if !strings.Contains(norm, want) {
			t.Fatalf("expected %q in normalized message %q", want, norm)
		}
	}
}

func TestWave2SystemContextHelpers_ContextsStorageAndSession(t *testing.T) {
	shutdownStorageProvider(nil)
	stopAsyncValidatorBestEffort(nil)

	var mu sync.Mutex
	ran := false
	runLocked(&mu, func() { ran = true })
	if !ran {
		t.Fatal("expected runLocked callback to run")
	}

	if sp, cleanup := initCheckCoordinationStorage(""); sp != nil {
		t.Fatal("expected nil storage for empty root")
	} else {
		cleanup()
	}

	if profileOrDefault("", "fallback") != "fallback" || ProjectRootOrResolveDot("/abs/root") != "/abs/root" {
		t.Fatal("unexpected profileOrDefault or ProjectRootOrResolveDot")
	}
	if _, err := resolveContextProjectRoot(nil); err == nil {
		t.Fatal("expected error for nil cli context")
	}
	if gotCtx, gotLogger, err := resolveContextAndLogger(&cobra.Command{}, "system"); err != nil || gotCtx == nil || gotLogger == nil {
		t.Fatalf("resolveContextAndLogger fallback: ctx=%v logger=%v err=%v", gotCtx, gotLogger, err)
	}
	if getCommandSystemContext(nil) == nil {
		t.Fatal("expected non-nil system context for nil cmd")
	}

	// Stub storage provider injected in cmd.Context() exercises openSystemStorageWithContext + withSystemStorageContext
	stub := &systemWave2StubStorage{}
	cmd := &cobra.Command{Use: "test"}
	rootDir := t.TempDir()
	cliCtx := cli.ContextForProjectRoot(rootDir)
	cliCtx.Profile = "human"
	cmd.SetContext(cli.WithStorageProvider(context.Background(), stub))
	cli.SetContext(cmd, cliCtx)
	if resolveCommandProfile(cmd) != "human" {
		t.Fatalf("expected human profile, got %q", resolveCommandProfile(cmd))
	}
	if root, err := resolveRequiredProjectRoot(cmd); err != nil || root != rootDir {
		t.Fatalf("resolveRequiredProjectRoot: root=%q err=%v", root, err)
	}
	err := withSystemStorageContext(cmd, func(sess *SystemStorageSession) error {
		if _, err := sess.List(context.Background(), storage.ListFilter{}); err != nil {
			return err
		}
		if _, err := sess.Read(context.Background(), "ID-1"); err != nil {
			return err
		}
		return sess.Update(context.Background(), "ID-1", map[string]any{"k": "v"})
	})
	if err != nil || !stub.listCalled || !stub.readCalled || !stub.updateCalled {
		t.Fatalf("withSystemStorageContext failed: err=%v stub=%+v", err, stub)
	}
}

func TestWave2SystemContextHelpers_SeedingMetricsWalkAndParallel(t *testing.T) {
	ctx := context.Background()

	// initSeedingStorage error paths
	if _, _, err := initSeedingStorage(ctx, "", "seed"); err == nil {
		t.Fatal("expected error for empty root in initSeedingStorage")
	}
	origFactory := systemStorageFactoryProvider
	t.Cleanup(func() { systemStorageFactoryProvider = origFactory })
	systemStorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory boom")
	}
	if _, _, err := initSeedingStorage(ctx, t.TempDir(), "seed"); err == nil {
		t.Fatal("expected factory error in initSeedingStorage")
	}
	if _, err := getFileObjectStorage(ctx, t.TempDir()); err == nil {
		t.Fatal("expected factory error in getFileObjectStorage")
	}
	systemStorageFactoryProvider = origFactory

	// formatMigrationSummary (empty + non-empty + errors)
	sumEmpty := formatMigrationSummary("CAS", "Nothing to migrate", map[string]int{}, map[string][]error{"goal": {errors.New("e1")}}, ctx)
	if !strings.Contains(sumEmpty, "Nothing to migrate") || !strings.Contains(sumEmpty, "e1") {
		t.Fatalf("unexpected migration summary:\n%s", sumEmpty)
	}
	sumFull := formatMigrationSummary("CAS", "none", map[string]int{"goal": 3}, nil, ctx)
	if !strings.Contains(sumFull, "goal: 3 objects migrated") {
		t.Fatalf("unexpected non-empty migration summary:\n%s", sumFull)
	}

	// openAndAnalyzeCommandMetrics + generateFormattedAnalysisReport (json, yaml, table)
	projDir := t.TempDir()
	analyzer, analysis, err := openAndAnalyzeCommandMetrics(projDir)
	if err != nil || analyzer == nil || analysis == nil {
		t.Fatalf("openAndAnalyzeCommandMetrics failed: %v", err)
	}
	for _, fmtName := range []string{"json", "yaml", "table"} {
		out, fmtErr := generateFormattedAnalysisReport(analyzer, analysis, fmtName)
		if fmtErr != nil || len(out) == 0 {
			t.Fatalf("generateFormattedAnalysisReport(%s): err=%v len=%d", fmtName, fmtErr, len(out))
		}
	}

	// walkYAMLFiles + writeGoroutineProfile + global loaders + addIncludeResultsFlag
	walkDir := t.TempDir()
	for name, body := range map[string]string{"a.yaml": "x: 1", "b.yml": "y: 2", "c.txt": "skip", "._apple.yaml": "skip"} {
		if wErr := fileutil.WriteFile(filepath.Join(walkDir, name), []byte(body), 0600); wErr != nil {
			t.Fatalf("write %s: %v", name, wErr)
		}
	}
	var seen []string
	if wErr := walkYAMLFiles(walkDir, func(path string, _ fileutil.FileInfo) error {
		seen = append(seen, filepath.Base(path))
		return nil
	}); wErr != nil || len(seen) != 2 {
		t.Fatalf("walkYAMLFiles: seen=%v err=%v", seen, wErr)
	}
	profPath := filepath.Join(t.TempDir(), "goroutines.txt")
	if pErr := writeGoroutineProfile(profPath, 1); pErr != nil {
		t.Fatalf("writeGoroutineProfile failed: %v", pErr)
	}
	if pErr := writeGoroutineProfile(filepath.Join(walkDir, "missing-sub", "g.txt")); pErr == nil {
		t.Fatal("expected writeGoroutineProfile error for missing parent dir")
	}
}

func TestWave2SystemContextHelpers_ProcessExpandedSnapshotParallel(t *testing.T) {
	ctx := context.Background()
	cfg := expandedObjectProcessorConfig{NumWorkers: 2, RoutineLabel: "wave2_snap", Timeout: 5 * time.Second}

	// Empty slice returns zero stats
	emptyStats, err := processExpandedSnapshotParallel(ctx, nil, cfg, nil)
	if err != nil || emptyStats.Written != 0 || emptyStats.Skipped != 0 {
		t.Fatalf("empty snapshot stats=%+v err=%v", emptyStats, err)
	}

	// Mixed valid, skipped, error, and panic recovery
	items := []map[string]any{
		{objects.FieldKeyKind: "goal", objects.FieldKeyID: "G-1"},
		{objects.FieldKeyKind: "goal"}, // skipped (missing id)
		{objects.FieldKeyKind: "goal", objects.FieldKeyID: "G-ERR"},
		{objects.FieldKeyKind: "goal", objects.FieldKeyID: "G-PANIC"},
	}
	stats, err := processExpandedSnapshotParallel(ctx, items, cfg, func(_, id string, _ map[string]any) error {
		switch id {
		case "G-ERR":
			return errors.New("item error")
		case "G-PANIC":
			panic("boom")
		default:
			return nil
		}
	})
	if err == nil || stats.Written != 1 || stats.Skipped != 1 {
		t.Fatalf("mixed snapshot: stats=%+v err=%v", stats, err)
	}

	// Shared resources and flag helper
	res := initCheckSharedResources()
	if res == nil || res.SpecLoader == nil || res.LifecycleLoader == nil {
		t.Fatal("expected non-nil CheckSharedResources")
	}
	cmd := &cobra.Command{Use: "snap"}
	addIncludeResultsFlag(cmd)
	if cmd.Flags().Lookup("include-results") == nil {
		t.Fatal("expected include-results flag registered")
	}
	// Missing snapshot file error in loadAndExpandSnapshot
	cmd.Flags().String("input", "missing-snapshot.json", "")
	if _, snapErr := loadAndExpandSnapshot(cmd, filepath.Join(t.TempDir(), paths.ProjectDataDir)); snapErr == nil {
		t.Fatal("expected missing snapshot file error")
	}
}
