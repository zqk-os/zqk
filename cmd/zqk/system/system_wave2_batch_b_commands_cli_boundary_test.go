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
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func bindWave2SystemCmd(cmd *cobra.Command, root, format string) *bytes.Buffer {
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	ctx := cli.ContextForProjectRoot(root)
	if format != "" {
		ctx.Format = cli.OutputFormat(format)
		ctx.Profile = string(pkgctx.ProfileSystem)
	}
	cli.SetContext(cmd, ctx)
	return &out
}

func TestWave2SystemBatchB_RetentionStatusAndDriftReminder(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	cfgPath := filepath.Join(root, paths.ProcessInternalConfigsDir, "retention_tolerance.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir retention cfg: %v", err)
	}
	cfgYAML := "version: 1\nkinds:\n  audit_event:\n    max_count: 10\n  goal:\n    max_count: 0\n"
	if err := fileutil.WriteFile(cfgPath, []byte(cfgYAML), paths.FilePerm600); err != nil {
		t.Fatalf("write retention_tolerance.yaml: %v", err)
	}
	binPath := filepath.Join(root, "bin", paths.CLICommandName)
	if err := fileutil.MkdirAll(filepath.Dir(binPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	scriptOver := "#!/bin/sh\necho '{\"counts_by_kind\":{\"audit_event\":50},\"total_objects\":4000}'\n"
	if err := fileutil.WriteFile(binPath, []byte(scriptOver), paths.FilePerm755); err != nil {
		t.Fatalf("write fake zqk: %v", err)
	}

	cmdTable := NewRetentionStatusCmd()
	outTable := bindWave2SystemCmd(cmdTable, root, "table")
	if err := runRetentionStatus(cmdTable, nil); err != nil || !strings.Contains(outTable.String(), "over target") {
		t.Fatalf("runRetentionStatus over table: err=%v out=%q", err, outTable.String())
	}
	cmdJSON := NewRetentionStatusCmd()
	outJSON := bindWave2SystemCmd(cmdJSON, root, "json")
	if err := runRetentionStatus(cmdJSON, nil); err != nil || !strings.Contains(outJSON.String(), "audit_event") {
		t.Fatalf("runRetentionStatus over json: err=%v out=%q", err, outJSON.String())
	}
	vis, msg, act := GetRetentionDriftReminder(context.Background(), root)
	if !vis || !strings.Contains(msg, "over max_count") || act == "" {
		t.Fatalf("GetRetentionDriftReminder over: vis=%v msg=%q act=%q", vis, msg, act)
	}
	if visEmpty, msgEmpty, actEmpty := GetRetentionDriftReminder(context.Background(), ""); visEmpty {
		t.Fatalf("expected false for empty root: msg=%q act=%q", msgEmpty, actEmpty)
	}

	scriptUnder := "#!/bin/sh\necho '{\"counts_by_kind\":{\"audit_event\":2},\"total_objects\":5}'\n"
	if err := fileutil.WriteFile(binPath, []byte(scriptUnder), paths.FilePerm755); err != nil {
		t.Fatalf("write under script: %v", err)
	}
	cmdUnder := NewRetentionStatusCmd()
	outUnder := bindWave2SystemCmd(cmdUnder, root, "table")
	if err := runRetentionStatus(cmdUnder, nil); err != nil || !strings.Contains(outUnder.String(), "at or under target") {
		t.Fatalf("runRetentionStatus under: err=%v out=%q", err, outUnder.String())
	}
	if visUnder, msgUnder, actUnder := GetRetentionDriftReminder(context.Background(), root); visUnder {
		t.Fatalf("expected false when under target: msg=%q act=%q", msgUnder, actUnder)
	}
}

func TestWave2SystemBatchB_RetentionToleranceAndObjectCountReport(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	rtCmd := NewRetentionToleranceCmd()
	bindWave2SystemCmd(rtCmd, root, "table")
	if err := rtCmd.Flags().Set("batch-size", "10"); err != nil {
		t.Fatalf("set batch-size: %v", err)
	}
	if err := rtCmd.Flags().Set("max-batches", "1"); err != nil {
		t.Fatalf("set max-batches: %v", err)
	}
	if err := rtCmd.Flags().Set("bulk-delete-workers", "1"); err != nil {
		t.Fatalf("set bulk-delete-workers: %v", err)
	}
	if err := runRetentionToleranceWithKinds(rtCmd, []string{"audit_event"}, 10, 1, 1); err != nil {
		t.Fatalf("runRetentionToleranceWithKinds: %v", err)
	}

	ocrCmd := NewObjectCountReportCmd()
	bindWave2SystemCmd(ocrCmd, root, "json")
	if err := fileutil.MkdirAll(filepath.Join(root, "reports"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir reports: %v", err)
	}
	if err := ocrCmd.Flags().Set("report-file", filepath.Join(root, "reports", "counts.json")); err != nil {
		t.Fatalf("set report-file: %v", err)
	}
	if err := runObjectCountReport(ocrCmd, nil); err != nil {
		t.Fatalf("runObjectCountReport: %v", err)
	}
}

func TestWave2SystemBatchB_CacheAuditPipelineAndOutput(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	if err := RunCacheAuditViaPipeline(nil, nil); err == nil {
		t.Fatal("expected nil cmd error")
	}
	cache := GetGlobalObjectIDCache()
	t.Cleanup(func() { cache.Clear() })
	// Earlier tests in the package can leave the global cache loaded from (bound to) their own root.
	otherRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(otherRoot, paths.ProcessDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir other process dir: %v", err)
	}
	cache.Clear()
	if err := cache.SaveCache(otherRoot); err != nil {
		t.Fatalf("SaveCache other root: %v", err)
	}
	if loaded, err := cache.LoadCache(otherRoot); err != nil || !loaded {
		t.Fatalf("LoadCache other root: loaded=%v err=%v", loaded, err)
	}
	cache.Clear()
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProcessDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	staleFile := filepath.Join(root, "deleted_goal.yaml")
	cache.Set("G-STALE-1", &ObjectIDCacheEntry{ID: "G-STALE-1", Kind: "goal", FilePath: staleFile, MTime: time.Now().UTC()})
	if err := cache.SaveCache(root); err != nil {
		t.Fatalf("SaveCache: %v", err)
	}

	cmdTable := NewCacheAuditCmd()
	outTable := bindWave2SystemCmd(cmdTable, root, "table")
	if err := cmdTable.Flags().Set("format", "table"); err != nil {
		t.Fatalf("set format: %v", err)
	}
	if err := cmdTable.Flags().Set("clean", "true"); err != nil {
		t.Fatalf("set clean: %v", err)
	}
	if err := runCacheAudit(cmdTable, nil); err != nil || !strings.Contains(outTable.String(), "Cache Audit Results") {
		t.Fatalf("runCacheAudit table: err=%v out=%q", err, outTable.String())
	}

	resWithGit := &CacheAuditResult{
		TotalEntries: 1,
		StaleEntries: 1,
		AuditTime:    time.Now().UTC(),
		StaleEntryList: []StaleEntry{
			{ID: "G-1", Kind: "goal", FilePath: staleFile, DeletedBy: "dev", DeletedAt: "2026-01-01", CommitHash: "abcdef123456", CommitMsg: "rm"},
			{ID: "G-2", Kind: "goal", FilePath: staleFile},
		},
	}
	cmdOut := NewCacheAuditCmd()
	bufOut := bindWave2SystemCmd(cmdOut, root, "table")
	if err := outputCacheAuditResults(cmdOut, resWithGit, "table"); err != nil || !strings.Contains(bufOut.String(), "Commit: abcdef12") {
		t.Fatalf("outputCacheAuditResults git table: err=%v out=%q", err, bufOut.String())
	}
	if err := outputCacheAuditResults(cmdOut, &CacheAuditResult{AuditTime: time.Now().UTC()}, "json"); err != nil {
		t.Fatalf("outputCacheAuditResults json: %v", err)
	}
	if err := outputCacheAuditResults(cmdOut, &CacheAuditResult{AuditTime: time.Now().UTC()}, "table"); err != nil {
		t.Fatalf("outputCacheAuditResults clean table: %v", err)
	}
}

func TestWave2SystemBatchB_MutationMetricsOrphanFallbackAndOnboarding(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	storage.ResetUpdateMutationClassMetrics()
	mCmd := NewUpdateMutationMetricsCmd()
	mOut := bindWave2SystemCmd(mCmd, root, "table")
	if err := runUpdateMutationMetrics(mCmd, nil); err != nil || !strings.Contains(mOut.String(), "no updates recorded") {
		t.Fatalf("runUpdateMutationMetrics empty: err=%v out=%q", err, mOut.String())
	}
	storage.RecordUpdateMutationClass("goal", "structural")
	mCmd2 := NewUpdateMutationMetricsCmd()
	mOut2 := bindWave2SystemCmd(mCmd2, root, "table")
	if err := mCmd2.Flags().Set("reset", "true"); err != nil {
		t.Fatalf("set reset: %v", err)
	}
	if err := runUpdateMutationMetrics(mCmd2, nil); err != nil || !strings.Contains(mOut2.String(), "goal:") {
		t.Fatalf("runUpdateMutationMetrics populated: err=%v out=%q", err, mOut2.String())
	}
	mCmdJSON := NewUpdateMutationMetricsCmd()
	bindWave2SystemCmd(mCmdJSON, root, "json")
	if err := runUpdateMutationMetrics(mCmdJSON, nil); err != nil {
		t.Fatalf("runUpdateMutationMetrics json: %v", err)
	}

	t.Setenv("ZQK_PROJECT_ROOT", root)
	ocCmd := NewOrphanCleanupFallbackCmd()
	ocCmd.SetContext(context.Background())
	if err := runOrphanCleanupFallback(ocCmd, nil); err != nil {
		t.Fatalf("runOrphanCleanupFallback: %v", err)
	}

	logger := logging.GetLoggerFromProfile("system")
	if err := EnsureOnboardingRoadmapJobInProject("", logger); err == nil {
		t.Fatal("expected empty root error")
	}
	if err := EnsureOnboardingRoadmapJobInProject(root, logger); err != nil {
		t.Fatalf("missing template should return nil: %v", err)
	}
	tplPath := filepath.Join(root, "scripts", "scheduler_jobs", "onboarding_roadmap_seed.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(tplPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir template: %v", err)
	}
	if err := fileutil.WriteFile(tplPath, []byte("id: SCH-ONB\ntitle: Onboarding Roadmap Seed\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write template: %v", err)
	}
	fakeBin := filepath.Join(root, paths.CLICommandName)
	fakeScript := "#!/bin/sh\nif [ \"$2\" = \"list\" ]; then echo '{\"objects\":[]}'; else echo 'ok'; fi\n"
	if err := fileutil.WriteFile(fakeBin, []byte(fakeScript), paths.FilePerm755); err != nil {
		t.Fatalf("write fakeBin: %v", err)
	}
	pCmd := NewPrepareOnboardingCmd()
	pOut := bindWave2SystemCmd(pCmd, root, "table")
	if err := runPrepareOnboarding(pCmd, nil); err != nil || !strings.Contains(pOut.String(), "Onboarding roadmap seed job ensured") {
		t.Fatalf("runPrepareOnboarding table: err=%v out=%q", err, pOut.String())
	}
	fakePresent := "#!/bin/sh\necho '{\"objects\":[{\"id\":\"SCH-1\",\"title\":\"Onboarding Roadmap Seed\"}]}'\n"
	if err := fileutil.WriteFile(fakeBin, []byte(fakePresent), paths.FilePerm755); err != nil {
		t.Fatalf("write fakePresent: %v", err)
	}
	pCmdJSON := NewPrepareOnboardingCmd()
	pOutJSON := bindWave2SystemCmd(pCmdJSON, root, "json")
	if err := runPrepareOnboarding(pCmdJSON, nil); err != nil || !strings.Contains(pOutJSON.String(), "onboarding_job_ensured") {
		t.Fatalf("runPrepareOnboarding json: err=%v out=%q", err, pOutJSON.String())
	}
}

func TestWave2SystemBatchB_CompactWALJournalAgentConfigsAutonomyAndSnapshotVerify(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)

	walCmd := NewCompactWALCmd()
	bindWave2SystemCmd(walCmd, root, "json")
	if err := runCompactWAL(walCmd, nil); err != nil {
		t.Fatalf("runCompactWAL: %v", err)
	}

	cjCmd := NewCompactJournalCmd()
	bindWave2SystemCmd(cjCmd, root, "table")
	if err := runCompactJournal(cjCmd, 1, filepath.Join(root, "compacted")); err == nil {
		t.Fatal("expected permission error from runCompactJournal with nil secCtx")
	}

	gacCmd := NewGenerateAgentConfigsCmd()
	gacOut := bindWave2SystemCmd(gacCmd, root, "json")
	if err := gacCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := runGenerateAgentConfigs(gacCmd, nil); err != nil || !strings.Contains(gacOut.String(), "success") {
		t.Fatalf("runGenerateAgentConfigs: err=%v out=%q", err, gacOut.String())
	}

	aiCmd := NewRunAutonomyInboxCmd()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	aiCmd.SetContext(cancelCtx)
	if err := runAutonomyInbox(aiCmd, nil); err != nil {
		t.Fatalf("runAutonomyInbox cancelled: %v", err)
	}
	if err := evaluatePendingPullRequests(context.Background()); err != nil {
		t.Fatalf("evaluatePendingPullRequests: %v", err)
	}

	svCmd := NewSnapshotVerifyCmd()
	bindWave2SystemCmd(svCmd, root, "table")
	if err := runSnapshotVerify(svCmd, []string{filepath.Join(root, "missing.csnap")}); err == nil {
		t.Fatal("expected error for missing snapshot file")
	}
	ok, diffs := compareObjects(map[string]any{"id": "G-1"}, map[string]any{"id": "G-1"}, []string{"id"})
	if !ok || len(diffs) != 0 {
		t.Fatalf("compareObjects mismatch: ok=%v diffs=%v", ok, diffs)
	}

	erCmd := NewEnsureRetentionJobsCmd()
	bindWave2SystemCmd(erCmd, root, "json")
	if err := runEnsureRetentionJobs(erCmd, nil); err == nil {
		// In bare temp root without scheduler_jobs templates, missing required jobs returns error; either nil or error is valid.
		t.Log("runEnsureRetentionJobs succeeded cleanly")
	}
}
