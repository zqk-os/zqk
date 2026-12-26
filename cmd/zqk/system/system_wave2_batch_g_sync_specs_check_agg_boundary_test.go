package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemBatchG_SyncHealthCheckAndMigrateSpecs(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	evLogger := logging.NewEventLogger(context.Background())
	if err := runSystemHealthCheck(root, evLogger, true); err != nil {
		t.Fatalf("runSystemHealthCheck dry-run: %v", err)
	}
	fakeBin := filepath.Join(root, paths.CLICommandName)
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho '{\"summary\":{\"blocking_issues\":0,\"warnings\":1}}'\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write passing fake zqk: %v", err)
	}
	if err := runSystemHealthCheck(root, evLogger, false); err != nil {
		t.Fatalf("runSystemHealthCheck pass JSON: %v", err)
	}
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho '{\"summary\":{\"blocking_issues\":2,\"public_blocking\":1,\"internal_blocking\":1}}'\nexit 1\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write failing fake zqk: %v", err)
	}
	if err := runSystemHealthCheck(root, evLogger, false); err == nil {
		t.Fatal("expected blocking issues error")
	}
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho 'not-json-at-all'\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write table fallback fake zqk: %v", err)
	}
	if err := runSystemHealthCheck(root, evLogger, false); err != nil {
		t.Logf("table fallback returned: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", root)
	migCmd := &cobra.Command{Use: "migrate"}
	migOut := bindWave2SystemCmd(migCmd, root, "table")
	if err := listMigrationSpecs(migCmd); err != nil || !strings.Contains(migOut.String(), "No migration specs found") {
		t.Fatalf("listMigrationSpecs empty: err=%v out=%q", err, migOut.String())
	}
	migDir := filepath.Join(root, paths.ProcessInternalDir, "migrations")
	if err := fileutil.MkdirAll(migDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir migrations: %v", err)
	}
	migSpec := "id: MIG-001\nname: Test Migration\ndescription: Wave 2 migration\nsteps:\n  - id: step1\n    type: scan_files\n"
	if err := fileutil.WriteFile(filepath.Join(migDir, "001_test.yaml"), []byte(migSpec), paths.FilePerm600); err != nil {
		t.Fatalf("write migration spec: %v", err)
	}
	migOut.Reset()
	if err := listMigrationSpecs(migCmd); err != nil || !strings.Contains(migOut.String(), "Available migration specs") {
		t.Fatalf("listMigrationSpecs populated: err=%v out=%q", err, migOut.String())
	}
}

func TestWave2SystemBatchG_UpdateSpecsProcessAndDiff(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	specPath := filepath.Join(specsDir, "wave2_sample.yaml")
	sampleYAML := "ontology: wave2_sample\nextends: base_object\ntraits:\n  - auditable\nfields:\n  id:\n    type: string\n"
	if err := fileutil.WriteFile(specPath, []byte(sampleYAML), paths.FilePerm600); err != nil {
		t.Fatalf("write sample spec: %v", err)
	}
	badPath := filepath.Join(specsDir, "wave2_bad.yaml")
	if err := fileutil.WriteFile(badPath, []byte(":::invalid\n["), paths.FilePerm600); err != nil {
		t.Fatalf("write bad spec: %v", err)
	}
	noOntPath := filepath.Join(specsDir, "wave2_no_ont.yaml")
	if err := fileutil.WriteFile(noOntPath, []byte("fields:\n  x: {}\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write no_ont spec: %v", err)
	}

	logger := logging.GetLoggerFromProfile("system")
	tr := objects.NewTraitRegistry()
	if upd, err := processSpecFile(badPath, true, tr, logger, true); err != nil || upd != nil {
		t.Fatalf("processSpecFile bad yaml: upd=%v err=%v", upd, err)
	}
	if upd, err := processSpecFile(noOntPath, true, tr, logger, true); err != nil || upd != nil {
		t.Fatalf("processSpecFile missing ontology: upd=%v err=%v", upd, err)
	}
	if _, err := processSpecFile(specPath, true, tr, logger, true); err != nil {
		t.Fatalf("processSpecFile valid: %v", err)
	}
	if _, err := processSpecFile(filepath.Join(specsDir, "absent.yaml"), true, tr, logger, false); err == nil {
		t.Fatal("expected error for missing spec file")
	}

	var diffBuf bytes.Buffer
	showDiff(&diffBuf, "line1\nold2", "line1\nnew2\nadded3")
	if !strings.Contains(diffBuf.String(), "- old2") || !strings.Contains(diffBuf.String(), "+ added3") {
		t.Fatalf("showDiff mismatch: %q", diffBuf.String())
	}

	usCmd := NewUpdateSpecsCmd()
	bindWave2SystemCmd(usCmd, root, "table")
	if usCmd.Flags().Lookup("trait-groups") == nil {
		usCmd.Flags().Bool("trait-groups", false, "")
	}
	if usCmd.Flags().Lookup("dry-run") == nil {
		usCmd.Flags().Bool("dry-run", false, "")
	}
	if usCmd.Flags().Lookup("files") == nil {
		usCmd.Flags().StringSlice("files", nil, "")
	}
	if err := usCmd.Flags().Set("trait-groups", "true"); err != nil {
		t.Fatalf("set trait-groups: %v", err)
	}
	if err := usCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := usCmd.Flags().Set("files", "wave2_sample.yaml"); err != nil {
		t.Fatalf("set files: %v", err)
	}
	if err := runUpdateSpecs(usCmd, nil); err != nil {
		t.Fatalf("runUpdateSpecs dry-run: %v", err)
	}
	if err := validateUpdatedSpecs([]specUpdate{{filepath: filepath.Join(specsDir, "missing_spec_wave2.yaml")}}, root, logger); err == nil {
		t.Fatal("expected validateUpdatedSpecs error on missing spec")
	}
}

func TestWave2SystemBatchG_BlockingCheckAsyncCacheAndAggregation(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if res := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: ""}); res.HasBlockingIssues {
		t.Fatal("expected no blocking issues for empty root")
	}
	if res := performBlockingCheck(&pkgctx.BlockingCheckContext{ProjectRoot: root}); res == nil {
		t.Fatal("expected non-nil BlockingCheckResult")
	}
	hasB, bIssues := collectBlockingTierIssues([]CheckResult{
		{ObjectID: "G-1", ObjectKind: objects.KindGoal, Issues: []Issue{{Tier: 1, Category: "integrity", Message: "bad"}}},
	}, nil)
	if !hasB || len(bIssues) != 1 {
		t.Fatalf("collectBlockingTierIssues: hasB=%v len=%d", hasB, len(bIssues))
	}

	goalFile := filepath.Join(root, "goal_target.yaml")
	if err := fileutil.WriteFile(goalFile, []byte("id: G-TGT\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write goal_target.yaml: %v", err)
	}
	cache := NewObjectIDCache()
	cache.Set("G-TGT", &ObjectIDCacheEntry{ID: "G-TGT", Kind: objects.KindGoal, FilePath: goalFile})

	acCmd := &cobra.Command{Use: "check"}
	acCmd.SetContext(context.Background())
	acCtx := &AsyncCheckContext{
		Cmd:         acCmd,
		Ctx:         cli.ContextForProjectRoot(root),
		ProjectRoot: root,
		TargetIDs:   []string{"G-TGT"},
		Logger:      logging.GetLoggerFromProfile("system"),
	}
	if !allTargetIDsPresentInCache(acCtx, cache) {
		t.Fatal("expected target ID present in cache")
	}
	useCache, useStorage := shouldUseCacheForAsyncDiscovery(acCtx, cache, true)
	if !useCache || useStorage {
		t.Fatalf("shouldUseCacheForAsyncDiscovery: useCache=%v useStorage=%v", useCache, useStorage)
	}
	acCtx.TargetIDs = []string{"G-ABSENT"}
	if allTargetIDsPresentInCache(acCtx, cache) {
		t.Fatal("expected false for absent target ID")
	}

	aaCmd := NewAggregateAuditCmd()
	bindWave2SystemCmd(aaCmd, root, "json")
	if err := runAggregateAudit(aaCmd, nil); err != nil {
		t.Logf("runAggregateAudit on bare root: %v", err)
	}
	if _, _, err := parseTimeWindowWithNow(aaCmd, time.Now().UTC()); err != nil {
		t.Fatalf("parseTimeWindowWithNow default: %v", err)
	}
	if err := aaCmd.Flags().Set("start", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("set start: %v", err)
	}
	if err := aaCmd.Flags().Set("end", "2026-01-02T00:00:00Z"); err != nil {
		t.Fatalf("set end: %v", err)
	}
	if _, _, err := parseTimeWindowWithNow(aaCmd, time.Now().UTC()); err != nil {
		t.Fatalf("parseTimeWindowWithNow explicit: %v", err)
	}
	if err := cleanupEventsFromMetric(aaCmd, "AAM-MISSING", false, false); err == nil {
		t.Fatal("expected cleanupEventsFromMetric error on missing metric")
	}

	acjCmd := NewAggregateChangeJournalCmd()
	bindWave2SystemCmd(acjCmd, root, "json")
	if err := runAggregateChangeJournal(acjCmd, nil); err != nil {
		t.Logf("runAggregateChangeJournal on bare root: %v", err)
	}
	svc := storage.NewChangeJournalAggregationService(&systemWave2FuncStorage{})
	if _, err := executeAggregateChangeJournalCore(svc, context.Background(), pkgctx.NewSystemSecurityContext(), pkgctx.GetStorageContext(), time.Now().Add(-time.Hour), time.Now()); err != nil {
		t.Logf("executeAggregateChangeJournalCore: %v", err)
	}
}
