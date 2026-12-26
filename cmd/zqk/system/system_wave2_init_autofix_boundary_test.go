package system

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWave2SystemInitHelpers_FailureCollectorsAndGuards(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	root := t.TempDir()

	// determineProjectRoot with ZQK_PROJECT_ROOT and ZQK_TEST_ROOT
	t.Setenv("ZQK_PROJECT_ROOT", root)
	if got := determineProjectRoot(); got != root {
		t.Fatalf("expected ZQK_PROJECT_ROOT=%q, got %q", root, got)
	}
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", root)
	if got := determineProjectRoot(); got != root {
		t.Fatalf("expected ZQK_TEST_ROOT=%q, got %q", root, got)
	}
	t.Setenv("ZQK_TEST_ROOT", filepath.Join(root, "does-not-exist"))
	if got := determineProjectRoot(); got != "" {
		t.Fatalf("expected empty root for nonexistent path, got %q", got)
	}

	// collectMCPInstallFailures + collectAgentOnboardFailures + writeFailureStrings + splitJoinedWriteFailures
	mcpRes := &mcp.InstallResult{
		Targets: []mcp.InstallTarget{
			{IDE: "cursor", Path: filepath.Join(root, ".cursor", "mcp.json"), Action: "failed", Detail: "perm denied"},
		},
	}
	mcpFails := collectMCPInstallFailures(root, mcpRes, errors.New("mcp boom"), logger)
	if len(mcpFails) < 2 {
		t.Fatalf("expected >=2 MCP failures, got %v", mcpFails)
	}
	if f := collectAgentOnboardFailures(nil, errors.New("onboard err"), logger); len(f) != 1 {
		t.Fatalf("expected 1 onboard error failure, got %v", f)
	}
	onboardRes := &agentonboard.Result{
		Status: agentonboard.ResultFailed,
		Stages: map[string]agentonboard.StageResult{
			"ok":     {Status: agentonboard.StageOK},
			"detail": {Status: agentonboard.StageFailed, Detail: map[string]any{"write_failures": []any{"p1 failed", "p2 failed"}}},
			"joined": {Status: agentonboard.StageFailed, Error: "a failed; b failed"},
			"empty":  {Status: agentonboard.StageFailed, Error: "   "},
		},
	}
	if f := collectAgentOnboardFailures(onboardRes, nil, logger); len(f) != 4 {
		t.Fatalf("expected 4 onboard failures, got %v", f)
	}
	if f := collectAgentOnboardFailures(&agentonboard.Result{Status: agentonboard.ResultBlocked}, nil, logger); len(f) != 1 {
		t.Fatalf("expected fallback blocked failure, got %v", f)
	}
	if len(writeFailureStrings([]string{"x"})) != 1 || writeFailureStrings(99) != nil {
		t.Fatal("unexpected writeFailureStrings behavior")
	}
	if splitJoinedWriteFailures("  ") != nil || len(splitJoinedWriteFailures("only one")) != 1 || len(splitJoinedWriteFailures("a; b")) != 2 {
		t.Fatal("unexpected splitJoinedWriteFailures behavior")
	}
}

func TestWave2SystemInitHelpers_DraftsInitGuardLegacyAndAutoFixPartition(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	root := t.TempDir()

	// isKernelInitialized + checkGreenfieldAlreadyInitialized
	if isKernelInitialized(root) {
		t.Fatal("fresh dir should not be initialized")
	}
	if err := checkGreenfieldAlreadyInitialized(root, false, logger); err != nil {
		t.Fatalf("fresh dir should pass checkGreenfieldAlreadyInitialized: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := checkGreenfieldAlreadyInitialized(root, false, logger); err != nil {
		t.Fatalf("partial .zqk should resume cleanly: %v", err)
	}
	procDir := datacell.ProcessPrimaryDir(root)
	if err := fileutil.MkdirAll(procDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(procDir, "marker.yaml"), []byte("id: X\n"), 0600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if !isKernelInitialized(root) {
		t.Fatal("expected initialized with non-empty process dir")
	}
	if err := checkGreenfieldAlreadyInitialized(root, false, logger); err == nil {
		t.Fatal("expected already-initialized error without --force")
	}
	if err := checkGreenfieldAlreadyInitialized(root, true, logger); err != nil {
		t.Fatalf("--force should bypass already-initialized check: %v", err)
	}

	// discovery draft lifecycle + createBaseOntologies + runLegacyDiscoverWizard
	if hasDiscoveryDraft(root) {
		t.Fatal("expected no discovery draft initially")
	}
	saveDiscoveryDraft(root, &discoveryDraft{ProjectType: "cli", Vision: "Ship"})
	if !hasDiscoveryDraft(root) || readDiscoveryDraft(root).Vision != "Ship" {
		t.Fatal("expected saved discovery draft readable")
	}
	clearDiscoveryDraft(root)
	if hasDiscoveryDraft(root) {
		t.Fatal("expected discovery draft cleared")
	}
	if err := createBaseOntologies(root); err != nil {
		t.Fatalf("createBaseOntologies: %v", err)
	}
	if err := runLegacyDiscoverWizard(t.TempDir(), logger); err != nil {
		t.Fatalf("runLegacyDiscoverWizard(empty): %v", err)
	}

	// check_impl_autofix helpers: wave5PartitionAutoFixIssues & wave5LogNoOpAutoFixIssue
	fixCtx := &AutoFixContext{AutoFix: true, Force: true, Logger: logger}
	issues := []Issue{
		{Tier: 1, Category: "integrity", Message: "Hash mismatch detected", AutoFixable: true},
		{Tier: 2, Category: "instance_validation", Message: "Field id does not match pattern", AutoFixable: false},
		{Tier: 2, Category: "instance_validation", Message: "invalid datatype for count", AutoFixable: false},
		{Tier: 2, Category: "schema", Message: "other", AutoFixable: true},
		{Tier: 3, Category: "info", Message: "note", AutoFixable: false},
	}
	hmLegacy, otherLegacy := wave5PartitionAutoFixIssues(issues, fixCtx, filepath.Join(root, "GOAL-1.yaml"))
	hmCAS, otherCAS := wave5PartitionAutoFixIssues(issues, fixCtx, filepath.Join(root, strings.Repeat("a", 64)+".yaml"))
	if len(hmLegacy) != 1 || len(hmCAS) != 0 || len(otherCAS) <= len(otherLegacy) {
		t.Fatalf("unexpected partition: legacy=(%d,%d) cas=(%d,%d)", len(hmLegacy), len(otherLegacy), len(hmCAS), len(otherCAS))
	}
	for _, iss := range issues {
		wave5LogNoOpAutoFixIssue(fixCtx, "GOAL-1", iss)
	}
	if objects.KindGoal == "" {
		t.Fatal("unexpected empty KindGoal")
	}
}
