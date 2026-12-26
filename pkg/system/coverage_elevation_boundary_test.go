// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package system

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func covElevWriteExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, []byte(body), paths.FilePerm755); err != nil {
		t.Fatalf("write executable %s: %v", path, err)
	}
}

func covElevSeedWALMismatch(t *testing.T, root, kind, objectID, walStatus, casStatus string, casOffset time.Duration) string {
	t.Helper()
	wal, err := lifecycle.GetOrCreateLifecycleWAL(root)
	if err != nil {
		t.Fatalf("GetOrCreateLifecycleWAL: %v", err)
	}
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         objectID,
		FromStatus: "conceptual",
		ToStatus:   walStatus,
	}); err != nil {
		t.Fatalf("Append WAL: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}
	lifecycle.InvalidateWALStatusCache(root)
	st, found, err := lifecycle.LookupLatestWALState(root, kind, objectID)
	if err != nil || !found {
		t.Fatalf("LookupLatestWALState: found=%v err=%v", found, err)
	}

	kindDir := filepath.Join(root, paths.ProjectDataDir, "process", kind+"s")
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	content := []byte("id: " + objectID + "\nkind: " + kind + "\ntitle: Boundary Goal\nstatus: " + casStatus + "\n")
	hash := storage.CalculateSHA256Hash(content)
	filePath := filepath.Join(kindDir, hash+".yaml")
	if err := fileutil.WriteFile(filePath, content, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	mtime := st.Timestamp.UTC().Add(casOffset)
	if err := os.Chtimes(filePath, mtime, mtime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	return filePath
}

func TestCoverageElevation_SanitizeAndValidateCommandBoundaries(t *testing.T) {
	t.Parallel()

	if got := SanitizeRecipeCommand(""); got != "" {
		t.Fatalf("expected empty sanitized command, got %q", got)
	}
	if err := ValidateRecipeCommand(`""`); err == nil || !strings.Contains(err.Error(), "no executable tokens") {
		t.Fatalf("expected no executable tokens error, got %v", err)
	}

	invalidSafeCases := []struct {
		name    string
		cmd     string
		wantErr string
	}{
		{"empty", "   ", "cannot be empty"},
		{"empty_quotes", `""`, "no executable tokens"},
		{"missing_subcommand", "zqk", "lacks a subcommand verb"},
		{"system_missing_subverb", "zqk system", "system command requires a subcommand"},
		{"object_missing_verb", "zqk object", "object command requires a verb"},
		{"object_non_whitelisted", "zqk object promote OBJ-1", "is not whitelisted"},
		{"unknown_top_verb", "zqk workflow status", "command verb"},
	}
	for _, tc := range invalidSafeCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateSafeCommand(tc.cmd, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ValidateSafeCommand(%q) = %v, want substring %q", tc.cmd, err, tc.wantErr)
			}
		})
	}

	if !IsSafeRemedyCommand("zqk system check --auto-fix OBJ-1") {
		t.Fatal("expected IsSafeRemedyCommand without projectRoot arg to accept safe relative command")
	}
	if IsSafeRemedyCommand("zqk system check /etc/passwd") {
		t.Fatal("expected IsSafeRemedyCommand without projectRoot arg to reject absolute path")
	}
}

func TestCoverageElevation_DefaultRunnerAndApplyRunCommand(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	engine := NewDiagnosticsRemedyEngine(root)
	runner := engine.defaultRunner()

	if _, err := runner(context.Background(), `""`); err == nil || !strings.Contains(err.Error(), "no command tokens") {
		t.Fatalf("expected no command tokens error, got %v", err)
	}

	stubBin := filepath.Join(root, "bin", paths.CLICommandName)
	covElevWriteExecutable(t, stubBin, "#!/bin/sh\nprintf 'remedy-ok\\n'\nexit 0\n")

	out, err := runner(context.Background(), paths.CLICommandName+" system check --auto-fix OBJ-1")
	if err != nil || strings.TrimSpace(out) != "remedy-ok" {
		t.Fatalf("defaultRunner ok stub: out=%q err=%v", out, err)
	}

	// Empty stdout fallback detail inside applyRunCommand using defaultRunner (CommandRunner == nil).
	covElevWriteExecutable(t, stubBin, "#!/bin/sh\nexit 0\n")
	plan := RemedyPlan{
		ID:         "REMEDY-DEFAULT-RUNNER-SILENT",
		ActionType: ActionRunCommand,
		Command:    paths.CLICommandName + " system check --auto-fix OBJ-2",
		AutoApply:  true,
	}
	outcome := engine.applyRunCommand(context.Background(), plan)
	if !outcome.Applied || !strings.Contains(outcome.Detail, "executed remedy command:") {
		t.Fatalf("expected silent runner fallback detail, got %+v", outcome)
	}

	// Non-zero exit from project binary stub surfaces wrapped error.
	covElevWriteExecutable(t, stubBin, "#!/bin/sh\nprintf 'boom-stderr\\n' >&2\nexit 2\n")
	failOut, failErr := runner(context.Background(), paths.CLICommandName+" system check OBJ-3")
	if failErr == nil || !strings.Contains(failOut, "boom-stderr") {
		t.Fatalf("expected failing stub error with output, got out=%q err=%v", failOut, failErr)
	}

	// Fallback when project binary does not exist exercises nonexistent-exe error branch cleanly.
	noBinEngine := NewDiagnosticsRemedyEngine(t.TempDir())
	if _, err := noBinEngine.defaultRunner()(context.Background(), filepath.Join(root, "missing-bin")+" arg1"); err == nil {
		t.Fatal("expected error for missing executable")
	}
}

func TestCoverageElevation_WALReconcileOlderMtimeAlreadySyncedAndError(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	t.Cleanup(func() {
		if err := lifecycle.CloseLifecycleWAL(root); err != nil {
			t.Logf("CloseLifecycleWAL: %v", err)
		}
		lifecycle.InvalidateWALStatusCache(root)
	})

	// Seed with CAS mtime older than WAL timestamp (casOffset < 0) to cover mtimeRelation == "<=".
	filePath := covElevSeedWALMismatch(t, root, "goal", "GOAL-COV-001", "active", "complete", -5*time.Second)
	engine := NewDiagnosticsRemedyEngine(root)

	cr := systemcheck.CheckResult{
		ObjectID:   "GOAL-COV-001",
		ObjectKind: "goal",
		FilePath:   filePath,
		Status:     "complete",
	}
	plan, ok := engine.diagnoseWALReconcilePlan(cr)
	if !ok || !strings.Contains(plan.Description, " <= wal_ts=") {
		t.Fatalf("expected eligible WAL plan with <= mtimeRelation, got ok=%v plan=%+v", ok, plan)
	}

	// First apply succeeds and reconciles WAL.
	first := engine.applyReconcileWAL(plan)
	if !first.Applied {
		t.Fatalf("expected first WAL reconcile to apply, got %+v", first)
	}

	// Second apply hits res.AlreadySynced branch.
	second := engine.applyReconcileWAL(plan)
	if second.Applied || !strings.Contains(second.Detail, "already matches CAS status") {
		t.Fatalf("expected AlreadySynced outcome on second apply, got %+v", second)
	}

	// Invalid plan hits ReconcileWALFromCAS error branch.
	bad := engine.applyReconcileWAL(RemedyPlan{
		ID:         "REMEDY-WAL-BAD",
		ActionType: ActionReconcileWAL,
		Kind:       "goal",
		Target:     "GOAL-MISSING",
		FilePath:   filepath.Join(root, "does-not-exist.yaml"),
	})
	if bad.Applied || bad.Error == "" {
		t.Fatalf("expected error outcome for invalid WAL reconcile plan, got %+v", bad)
	}
}

func TestCoverageElevation_DiskProbeStatVolumeError(t *testing.T) {
	t.Parallel()

	missing := filepath.Join(t.TempDir(), "nonexistent-mount-target")
	if _, _, err := statVolumeBytes(missing); err == nil {
		t.Fatalf("expected statVolumeBytes error for nonexistent path %q", missing)
	}
}

func TestCoverageElevation_HealthDigestAlignmentAndSpendBoundaries(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("empty_and_invalid_alignment_snapshots", func(t *testing.T) {
		t.Parallel()
		emptyRoot := t.TempDir()
		alignPath := filepath.Join(emptyRoot, paths.ProjectDataDir, AlignLatestRelPath)
		if err := fileutil.EnsureDir(filepath.Dir(alignPath)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(alignPath, []byte("   \n\t "), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		_, warns := collectAlignmentDigest(emptyRoot, fixedNow)
		if len(warns) == 0 || !strings.Contains(warns[0], "is empty") {
			t.Fatalf("expected empty alignment warning, got %v", warns)
		}

		if err := fileutil.WriteFile(alignPath, []byte("{broken-json"), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
		_, warns = collectAlignmentDigest(emptyRoot, fixedNow)
		if len(warns) == 0 || !strings.Contains(warns[0], "invalid JSON") {
			t.Fatalf("expected invalid JSON alignment warning, got %v", warns)
		}
	})

	t.Run("future_timestamp_gaps_array_and_active_vision", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTestAlignmentSnapshot(t, root, map[string]any{
			"overall_alignment_score": 92.0,
			"active_vision":           "  VIS-BOUNDARY-1  ",
			"computed_at":             fixedNow.Add(15 * time.Minute).Format(time.RFC3339),
			"gaps":                    []any{"gap-1", "gap-2", "gap-3"},
		}, fixedNow)

		got, warns := collectAlignmentDigest(root, fixedNow)
		if len(warns) != 0 || !got.Available {
			t.Fatalf("expected valid alignment digest, got %+v warns=%v", got, warns)
		}
		if got.Age != 0 || got.GapsCount != 3 || got.ActiveVision != "VIS-BOUNDARY-1" {
			t.Fatalf("unexpected alignment fields: age=%v gaps=%d vision=%q", got.Age, got.GapsCount, got.ActiveVision)
		}
	})

	t.Run("llm_ledger_unreadable_blank_lines_bad_ts_and_sorting", func(t *testing.T) {
		t.Parallel()
		dirLedgerRoot := t.TempDir()
		ledgerPath := paths.LLMUsageLedgerPath(dirLedgerRoot)
		if err := fileutil.MkdirAll(ledgerPath, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		_, warns := collectLLMSpendDigest(dirLedgerRoot, fixedNow.Add(-24*time.Hour))
		if len(warns) == 0 || !strings.Contains(warns[0], "unreadable") {
			t.Fatalf("expected unreadable ledger warning when path is directory, got %v", warns)
		}

		root := t.TempDir()
		ts := fixedNow.Add(-1 * time.Hour).Format(time.RFC3339)
		writeTestUsageLedger(t, root, []string{
			"",
			"   ",
			mustMarshalLine(t, digestUsageRecord{Timestamp: "not-a-timestamp", Provider: "x", Model: "y", TotalTokens: 99, Status: "success"}),
			mustMarshalLine(t, digestUsageRecord{Timestamp: ts, Provider: "beta", Model: "m-2", TotalTokens: 500, Status: "success"}),
			mustMarshalLine(t, digestUsageRecord{Timestamp: ts, Provider: "alpha", Model: "m-2", TotalTokens: 500, Status: "success"}),
			mustMarshalLine(t, digestUsageRecord{Timestamp: ts, Provider: "alpha", Model: "m-1", TotalTokens: 500, Status: "success"}),
		})

		spend, spendWarns := collectLLMSpendDigest(root, fixedNow.Add(-24*time.Hour))
		if len(spendWarns) != 0 || len(spend.ByProviderModel) != 3 {
			t.Fatalf("unexpected spend digest: %+v warns=%v", spend, spendWarns)
		}
		if spend.ByProviderModel[0].Provider != "alpha" || spend.ByProviderModel[0].Model != "m-1" ||
			spend.ByProviderModel[1].Model != "m-2" || spend.ByProviderModel[2].Provider != "beta" {
			t.Fatalf("unexpected tie-break sort order: %+v", spend.ByProviderModel)
		}
		if got := sortLLMSpendProviderStats(nil); got != nil {
			t.Fatalf("expected nil for empty grouped stats, got %+v", got)
		}
	})
}

func TestCoverageElevation_FormatHealthDigestTextUnavailableAndDefaults(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	out := FormatHealthDigestText(&HealthDigest{
		GeneratedAt: fixedNow,
		Window:      6 * time.Hour,
	})
	for _, want := range []string{
		"Workspace Health Digest [UNKNOWN]",
		"Window: 6h | Generated:",
		"1. Kernel Alignment\n   Status: unavailable",
		"2. Search ROI Compliance\n   Status: unavailable",
		"3. Rolling LLM Spend\n   Status: unavailable",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestCoverageElevation_SelfTestNilCtxTimeoutAndCheckBoundaries(t *testing.T) {
	t.Parallel()

	// RunSelfTest with nil context defaults to context.Background().
	var nilCtx context.Context
	rep := RunSelfTest(nilCtx, SelfTestOptions{
		ProjectRoot: buildSyntheticHealthyWorkspace(t, false),
		SkipMCP:     true,
	})
	if !rep.Passed {
		t.Fatalf("expected RunSelfTest(nil, ...) to pass, got:\n%s", FormatSelfTestText(rep))
	}

	// runBoundedSelfTestCheck detects ctx cancellation triggered during check execution.
	ctx, cancel := context.WithCancel(context.Background())
	chk := runBoundedSelfTestCheck(ctx, "cancel_mid_check", func() (string, string) {
		cancel()
		return SelfTestStatusPass, "completed just after cancel"
	})
	if chk.Status != SelfTestStatusFail || !strings.Contains(chk.Detail, "timeout exceeded") {
		t.Fatalf("expected fail with timeout exceeded, got %+v", chk)
	}

	// Workspace layout: empty root and missing .zqk/process.
	if st, detail := checkSelfTestWorkspaceLayout(""); st != SelfTestStatusFail || detail == "" {
		t.Fatalf("expected fail for empty workspace root, got st=%q detail=%q", st, detail)
	}
	noProcessRoot := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(noProcessRoot, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}
	if st, detail := checkSelfTestWorkspaceLayout(noProcessRoot); st != SelfTestStatusFail || !strings.Contains(detail, paths.ProcessDir) {
		t.Fatalf("expected missing process dir failure, got st=%q detail=%q", st, detail)
	}

	// Skill seals: empty root and empty skills directory.
	if st, detail := checkSelfTestSkillSeals(""); st != SelfTestStatusFail || detail == "" {
		t.Fatalf("expected fail for empty skill root, got st=%q detail=%q", st, detail)
	}
	emptySkillsRoot := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(emptySkillsRoot, paths.ProjectDataDir, paths.SkillsSubdir)); err != nil {
		t.Fatal(err)
	}
	if st, detail := checkSelfTestSkillSeals(emptySkillsRoot); st != SelfTestStatusSkip || !strings.Contains(detail, "no workspace skill packs found") {
		t.Fatalf("expected skip for empty skills dir, got st=%q detail=%q", st, detail)
	}

	// canonicalSelfTestPath fallback for nonexistent path where EvalSymlinks fails.
	nonExistent := filepath.Join(t.TempDir(), "does-not-exist", "child")
	if got := canonicalSelfTestPath(nonExistent); !strings.HasSuffix(got, filepath.Join("does-not-exist", "child")) {
		t.Fatalf("unexpected canonicalSelfTestPath fallback: %q", got)
	}

	// FormatSelfTestText with Passed=true and empty check status ("UNKNOWN").
	formatted := FormatSelfTestText(&SelfTestReport{
		Passed:      true,
		Total:       1,
		PassedCount: 1,
		Checks:      []SelfTestCheck{{Name: "custom", Status: "", Detail: "blank status"}},
	})
	if !strings.Contains(formatted, "Self-Test: PASS") || !strings.Contains(formatted, "[UNKNOWN] custom") {
		t.Fatalf("unexpected FormatSelfTestText output:\n%s", formatted)
	}
}

func TestCoverageElevation_SelfTestMCPConfigBoundaries(t *testing.T) {
	t.Parallel()

	if st, detail := checkSelfTestMCPConfig(""); st != SelfTestStatusFail || detail == "" {
		t.Fatalf("expected fail for empty root, got st=%q detail=%q", st, detail)
	}

	serverKey := brand.NamespacePrefix()
	cases := []struct {
		name    string
		doc     selfTestMCPDocument
		wantSub string
	}{
		{
			name:    "missing_server_entry",
			doc:     selfTestMCPDocument{MCPServers: map[string]selfTestMCPServer{}},
			wantSub: "missing",
		},
		{
			name: "unsupported_transport",
			doc: selfTestMCPDocument{MCPServers: map[string]selfTestMCPServer{
				serverKey: {Type: "sse", Command: "zqk"},
			}},
			wantSub: "unsupported transport",
		},
		{
			name: "missing_command",
			doc: selfTestMCPDocument{MCPServers: map[string]selfTestMCPServer{
				serverKey: {Type: selfTestMCPTransport, Command: "   "},
			}},
			wantSub: "missing command",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			raw, err := json.Marshal(tc.doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := fileutil.WriteStandardFile(filepath.Join(root, selfTestMCPConfigName), raw); err != nil {
				t.Fatal(err)
			}
			st, detail := checkSelfTestMCPConfig(root)
			if st != SelfTestStatusFail || !strings.Contains(detail, tc.wantSub) {
				t.Fatalf("checkSelfTestMCPConfig(%s) = (%q, %q), want fail containing %q", tc.name, st, detail, tc.wantSub)
			}
		})
	}
}
