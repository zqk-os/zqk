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
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storageaudit "github.com/zqk-os/zqk/pkg/storage/audit"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type wave2OrphanCASStub struct {
	idx *filecas.IDIndex
}

func (s *wave2OrphanCASStub) GetIndex() *filecas.IDIndex { return s.idx }

func TestWave2SystemOrphanScan_PredicatesAndWorkspaceGuards(t *testing.T) {
	if !isFullWorkspaceCheck(nil) {
		t.Fatal("nil cmd must be full workspace check")
	}
	cmd := &cobra.Command{Use: "check"}
	if err := cmd.Flags().Parse([]string{"all"}); err != nil || !isFullWorkspaceCheck(cmd) {
		t.Fatalf("all arg must be full check, err=%v", err)
	}
	cmdOne := &cobra.Command{Use: "check"}
	if err := cmdOne.Flags().Parse([]string{"GOAL-1"}); err != nil || isFullWorkspaceCheck(cmdOne) {
		t.Fatalf("specific ID must not be full check, err=%v", err)
	}

	for _, skip := range []string{objects.KindAuditEvent, objects.KindChangeJournalEntry, objects.KindMcpSession, objects.KindSchedulerJob, "command_spec", "custom_metric"} {
		if !shouldSkipKindForOrphanScan(skip) {
			t.Fatalf("expected %q skipped", skip)
		}
	}
	if shouldSkipKindForOrphanScan(objects.KindGoal) {
		t.Fatal("goal must not be skipped")
	}

	if casIndexSparseVersusDisk(5, 0) || !casIndexSparseVersusDisk(0, 3) || !casIndexSparseVersusDisk(2, 10) || casIndexSparseVersusDisk(5, 6) {
		t.Fatal("unexpected casIndexSparseVersusDisk result")
	}
	if strutil.ShortHash("", 8) != "" || strutil.ShortHash("abcd", 0) != "" || strutil.ShortHash("abcd", 8) != "abcd" || strutil.ShortHash("abcdefghij", 4) != "abcd" {
		t.Fatal("unexpected truncateHashPrefix result")
	}

	// detectOrphanedFilesWithContext guards: cancelled ctx, empty root, non-full check
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := detectOrphanedFilesWithContext(cancelledCtx, nil, t.TempDir(), nil, false); err == nil {
		t.Fatal("expected cancelled context error")
	}
	if got := detectOrphanedFiles(cmdOne, t.TempDir(), []CheckResult{{ObjectID: "X"}}, false); len(got) != 1 {
		t.Fatalf("non-full check should return original results, got %d", len(got))
	}
	if got, err := detectOrphanedFilesWithContext(context.Background(), nil, "", []CheckResult{{ObjectID: "Y"}}, false); err != nil || len(got) != 1 {
		t.Fatalf("empty root should pass through, got=%d err=%v", len(got), err)
	}
	tracked := buildTrackedPathsSet([]CheckResult{{FilePath: "/a/b/../c.yaml"}, {FilePath: ""}})
	if !tracked[filepath.Clean("/a/c.yaml")] || len(tracked) != 1 {
		t.Fatalf("unexpected tracked paths: %v", tracked)
	}
}

func TestWave2SystemOrphanScan_CollectEvaluateAndReindex(t *testing.T) {
	ctx := context.Background()
	kindDir := t.TempDir()

	// Seed ignored subdirs/files + untracked plain yaml + untracked CAS hash yaml in bucket subdir
	for _, sub := range []string{"schemas", "_internal", ".hidden", "bucket-a"} {
		if err := fileutil.MkdirAll(filepath.Join(kindDir, sub), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}
	hashOK := strings.Repeat("a", 64)
	hashDrift := strings.Repeat("b", 64)
	hashBad := strings.Repeat("c", 64)
	files := map[string]string{
		filepath.Join(kindDir, "schemas", "skip.yaml"):     "id: SKIP-1\n",
		filepath.Join(kindDir, ".dot.yaml"):                "id: SKIP-2\n",
		filepath.Join(kindDir, "notes.txt"):                "ignore\n",
		filepath.Join(kindDir, "plain.yaml"):               "id: GOAL-PLAIN\nkind: goal\n",
		filepath.Join(kindDir, "bucket-a", hashOK+".yaml"): "id: GOAL-REINDEX\nkind: goal\n",
		filepath.Join(kindDir, hashDrift+".yaml"):          "id: GOAL-DRIFT\nkind: goal\n",
		filepath.Join(kindDir, hashBad+".yaml"):            "kind: goal\n", // missing id
	}
	for p, body := range files {
		if err := fileutil.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	cas := openWave9CAS(kindDir, objects.KindGoal)
	if cas == nil || cas.GetIndex() == nil {
		t.Fatal("expected non-nil CAS and IDIndex")
	}
	if err := cas.GetIndex().SetMapping("GOAL-DRIFT", strings.Repeat("d", 64)); err != nil {
		t.Fatalf("seed drift mapping: %v", err)
	}
	state := &kindOrphanScanState{
		kind:          objects.KindGoal,
		kindDir:       kindDir,
		cas:           cas,
		indexMappings: map[string]string{"GOAL-DRIFT": strings.Repeat("d", 64)},
		indexedHashes: map[string]struct{}{strings.Repeat("d", 64): {}},
		trackedPaths:  map[string]bool{},
	}
	if err := collectKindYAMLFilesSinglePass(ctx, state); err != nil {
		t.Fatalf("collectKindYAMLFilesSinglePass failed: %v", err)
	}
	if state.diskHashCount != 3 || len(state.candidateFiles) != 4 {
		t.Fatalf("expected 3 hash files and 4 candidates, got hash=%d cands=%d", state.diskHashCount, len(state.candidateFiles))
	}

	// Sparse index warning result + evaluate non-autofix (drift, orphan, sparse-skip)
	if sp := buildSparseIndexResult(objects.KindGoal, kindDir, 1, 10); len(sp.Issues) != 1 {
		t.Fatalf("unexpected sparse result: %+v", sp)
	}
	for _, cand := range state.candidateFiles {
		res, emit := evaluateOrphanCandidate(ctx, state, cand)
		if !emit || len(res.Issues) == 0 {
			t.Fatalf("expected non-autofix issue for %s, got emit=%v res=%+v", cand.filename, emit, res)
		}
	}

	// Auto-fix mode: reindexes valid CAS hash & drift, flags bad CAS hash and plain yaml
	state.autoFix = true
	for _, cand := range state.candidateFiles {
		res, emit := evaluateOrphanCandidate(ctx, state, cand)
		if !emit {
			t.Fatalf("expected emitted result in autoFix mode for %s", cand.filename)
		}
		if cand.nameWithoutExt == hashOK && len(res.AutoFixed) == 0 {
			t.Fatalf("expected hashOK auto-fixed, got %+v", res)
		}
	}
	// Sparse + non-CAS plain file under autoFix
	state.sparseIndex = true
	if res := handleAutoFixOrphanCandidate(ctx, state, orphanCandidateFile{filename: "plain.yaml", nameWithoutExt: "plain", cleanPath: filepath.Join(kindDir, "plain.yaml")}); len(res.Issues) == 0 {
		t.Fatal("expected sparse plain file issue")
	}
}

func TestWave2SystemOrphanScan_FullWorkspaceScanAndReindexErrors(t *testing.T) {
	ctx := context.Background()
	projRoot := t.TempDir()
	goalsDir := filepath.Join(projRoot, paths.ProcessDir, "goals")
	if err := fileutil.MkdirAll(goalsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir goals: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(goalsDir, "orphan.yaml"), []byte("id: GOAL-ORPHAN\nkind: goal\n"), 0600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	var errBuf bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetErr(&errBuf)
	out, err := detectOrphanedFilesWithContext(ctx, cmd, projRoot, nil, false)
	if err != nil {
		t.Fatalf("detectOrphanedFilesWithContext failed: %v", err)
	}
	if len(out) == 0 && errBuf.Len() == 0 {
		t.Fatal("expected scan output or orphan results")
	}

	// reindexOrphanCASHashFile error branches: cancelled ctx & nil CAS index
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reindexOrphanCASHashFile(cancelledCtx, objects.KindGoal, goalsDir, "", "h", nil); err == nil {
		t.Fatal("expected cancelled error from reindexOrphanCASHashFile")
	}
	if _, err := reindexOrphanCASHashFile(ctx, objects.KindGoal, goalsDir, filepath.Join(goalsDir, "orphan.yaml"), strings.Repeat("e", 64), &wave2OrphanCASStub{idx: nil}); err == nil {
		t.Fatal("expected nil-index error from reindexOrphanCASHashFile")
	}
}

func TestWave2SystemAuditBuffer_AddMergeFindUpdateAndFlush(t *testing.T) {
	ResetAuditEventBuffer()
	t.Cleanup(ResetAuditEventBuffer)

	projRoot := t.TempDir()
	cliCtx := cli.ContextForProjectRoot(projRoot)
	cliCtx.Profile = "human"
	buf := GetAuditEventBuffer(cliCtx)
	if buf == nil {
		t.Fatal("expected non-nil AuditEventBuffer")
	}
	if buf.generateKey("G-1", "evt") != "G-1:evt" || buf.generateKey("", "evt") != "evt" {
		t.Fatal("unexpected generateKey output")
	}
	if mergeMetadata(nil, nil) != nil {
		t.Fatal("expected nil mergeMetadata(nil, nil)")
	}
	merged := mergeMetadata(nil, map[string]any{"a": 1})
	merged = mergeMetadata(merged, map[string]any{"b": 2})
	if merged["a"] != 1 || merged["b"] != 2 {
		t.Fatalf("unexpected merged metadata: %v", merged)
	}

	// Add new + update existing + AddHashMismatchFix new + update existing
	buf.Add("object_update", "GOAL-1", objects.KindGoal, "goals/g1.yaml", "op", "low", map[string]any{"k": 1})
	buf.Add("object_update", "GOAL-1", objects.KindGoal, "goals/g1.yaml", "op", "low", map[string]any{"k": 2})
	parsedObj := &parser.ParsedObject{ID: "GOAL-2"}
	fPath := filepath.Join(projRoot, "goals", "g2.yaml")
	buf.AddHashMismatchFix(parsedObj, fPath, objects.KindGoal, "oldhash", "newhash1")
	buf.AddHashMismatchFix(parsedObj, fPath, objects.KindGoal, "oldhash", "newhash2")
	if buf.GetBufferCount() != 2 {
		t.Fatalf("expected 2 buffered keys, got %d", buf.GetBufferCount())
	}
	sum := buf.GetBufferSummary()
	if sum["object_update"] != 2 || sum["hash_mismatch_fix"] != 2 {
		t.Fatalf("unexpected buffer summary: %v", sum)
	}

	// Seed an existing audit event in monthly dir to exercise findExistingAuditEvent + updateAuditEvent
	if _, _, err := buf.findExistingAuditEvent("", "evt"); err == nil {
		t.Fatal("expected error for empty targetID")
	}
	monthDir := storageaudit.MonthlyDir(projRoot, time.Now().UTC())
	if err := fileutil.MkdirAll(monthDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir monthly dir: %v", err)
	}
	auditFile := filepath.Join(monthDir, "AUD-EXISTING.yaml")
	yamlBody := "id: AUD-EXISTING\ntarget_id: GOAL-1\nevent_type: object_update\noccurrence_count: 1\ncreated_at: 2026-01-01T00:00:00Z\n"
	if err := fileutil.WriteFile(auditFile, []byte(yamlBody), 0600); err != nil {
		t.Fatalf("write existing audit file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(monthDir, "._skip.yaml"), []byte("bad"), 0600); err != nil {
		t.Fatalf("write appledouble file: %v", err)
	}
	found, foundPath, err := buf.findExistingAuditEvent("GOAL-1", "object_update")
	if err != nil || found == nil || foundPath != auditFile {
		t.Fatalf("findExistingAuditEvent failed: found=%v path=%q err=%v", found, foundPath, err)
	}
	if _, _, err := buf.findExistingAuditEvent("GOAL-MISSING", "object_update"); err == nil {
		t.Fatal("expected not-found error for GOAL-MISSING")
	}

	// Flush creates new event and reports update error when object_specs are absent; second empty Flush returns 0
	if flushed, flushErr := buf.Flush(); flushErr == nil || flushed != 1 {
		t.Fatalf("expected 1 flushed + update error, got flushed=%d err=%v", flushed, flushErr)
	}
	if flushed, flushErr := buf.Flush(); flushErr != nil || flushed != 0 {
		t.Fatalf("empty Flush failed: flushed=%d err=%v", flushed, flushErr)
	}
	if !isObjectKind(objects.KindGoal) || isObjectKind("not_a_kind") {
		t.Fatal("unexpected isObjectKind result")
	}
	createCacheAuditEvent("cache_update", "GOAL-1", objects.KindGoal, "", "op", "low", "system")
	createCacheAuditEvent("other", "AUD-1", objects.KindAuditEvent, "", "op", "low", "system")
}
