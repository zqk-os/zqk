package system

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/processhygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2SystemBatchI_HygieneScanCleanBranchesOnboardAndUpgrade(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	hsCmd := NewObjectHygieneScanCmd()
	hsOut := bindWave2SystemCmd(hsCmd, root, "table")
	if err := runObjectHygieneScan(hsCmd, nil); err != nil || !strings.Contains(hsOut.String(), "objects_scanned:") {
		t.Fatalf("runObjectHygieneScan table: err=%v out=%q", err, hsOut.String())
	}
	hsJSON := NewObjectHygieneScanCmd()
	hsJSONOut := bindWave2SystemCmd(hsJSON, root, "json")
	if err := runObjectHygieneScan(hsJSON, nil); err != nil || !strings.Contains(hsJSONOut.String(), "rules_source") {
		t.Fatalf("runObjectHygieneScan json: err=%v out=%q", err, hsJSONOut.String())
	}
	emitObjectHygieneScanEvent(context.Background(), root, 2, map[string]int{"rule_a": 2})
	if err := writeObjectHygieneScanOutput(hsCmd, objectHygieneScanResult{
		ProjectRoot:    root,
		RulesSource:    "embedded",
		FindingsByRule: map[string]int{"r1": 1},
		Findings:       []processhygiene.Finding{{Kind: "goal", ID: "G-1", RuleID: "r1", Field: "title", Value: "v"}},
	}); err != nil {
		t.Fatalf("writeObjectHygieneScanOutput: %v", err)
	}

	repo := initWave2TempGitRepo(t)
	t.Chdir(repo)
	cbCmd := NewCleanBranchesCmd()
	bindWave2SystemCmd(cbCmd, repo, "table")
	if err := cbCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := cbCmd.RunE(cbCmd, nil); err != nil {
		t.Fatalf("clean-branches dry-run: %v", err)
	}

	onbRes := &agentonboard.Result{
		Stages: map[string]agentonboard.StageResult{
			agentonboard.StageDetect: {Detail: map[string]any{"detected": []agentonboard.DetectedVendor{{ID: "cursor"}}}},
		},
	}
	if ids := resolveOnboardMCPVendorIDs(onbRes, "cursor,claude", false, false); len(ids) == 0 {
		t.Fatal("expected filtered vendor IDs")
	}
	if ids := resolveOnboardMCPVendorIDs(onbRes, "", true, false); len(ids) == 0 {
		t.Fatal("expected all vendor IDs")
	}
	if ids := resolveOnboardMCPVendorIDs(onbRes, "", false, true); ids != nil {
		t.Fatalf("expected nil for headless, got %v", ids)
	}
	if ids := resolveOnboardMCPVendorIDs(onbRes, "", false, false); len(ids) != 1 {
		t.Fatalf("expected detected vendor ID, got %v", ids)
	}
	renderAgentOnboardSummary(hsCmd, onbRes)

	stale := detectStaleDaemons(context.Background(), root, overseer.NewIPCClient(filepath.Join(root, "overseer.sock")), false, overseer.BinaryFingerprint{})
	if len(stale) != 0 {
		t.Fatalf("expected 0 stale daemons in temp root, got %v", stale)
	}
	if doc := runUpgradeMCPDoctor(context.Background(), root, true, true); doc == nil || doc.MCPReconnectNote == "" {
		t.Fatalf("runUpgradeMCPDoctor: %+v", doc)
	}
}

func TestWave2SystemBatchI_AgentIdentityStuckDiagStatusDashboardDataCellsAndStarterRemove(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_ACCOUNT_ID", "")
	t.Setenv("ZQK_AGENT_ID", "wave2-agent")

	stub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if id == "ACC-LIMITED" {
				return map[string]any{objects.FieldKeyID: id, "permissions": []any{"read:*"}}, nil
			}
			return map[string]any{objects.FieldKeyID: id, "permissions": []any{"write:*"}}, nil
		},
	}
	idCache := newAgentIdentityCheckCache(context.Background(), root, stub)
	if !isActiveAgentSession(map[string]any{objects.FieldKeyStatus: "active", objects.FieldKeyAgentID: "a1"}) {
		t.Fatal("expected active agent session")
	}
	if isActiveAgentSession(map[string]any{objects.FieldKeyStatus: "closed"}) {
		t.Fatal("expected inactive closed session")
	}
	if acc := resolveActiveAgentAccountIDWithCache(idCache); acc == "" {
		t.Fatal("expected non-empty resolved account ID")
	}
	if res := checkAgentHostWriteStarAccounts(context.Background(), root, stub); res == nil {
		t.Log("checkAgentHostWriteStarAccounts returned nil cleanly")
	}

	stuckCmd := &cobra.Command{Use: "check"}
	profPath := filepath.Join(root, "goroutines.pprof")
	stuckCmd.Flags().String("goroutine-profile", profPath, "")
	av := validation.NewAsyncValidator(context.Background(), root, 1, time.Second)
	dumpGoroutineStacksOnStuck(nil, time.Second)
	dumpGoroutineStacksOnStuck(&ValidationProgressContext{
		Cmd:       stuckCmd,
		Validator: av,
		Logger:    logging.GetLoggerFromProfile("system"),
	}, time.Second)

	if bin := resolveStatusCheckBinary(root); bin == "" {
		t.Fatal("expected resolved status check binary")
	}
	if h := getSystemHealthDataMCPFast(root); h["mcp_fast"] != true {
		t.Fatalf("getSystemHealthDataMCPFast: %+v", h)
	}
	if h := getSystemHealthData(""); h[objects.FieldKeyStatus] != "uninitialized" {
		t.Fatalf("getSystemHealthData empty: %+v", h)
	}
	planCmd := &cobra.Command{Use: "status"}
	planCmd.SetContext(context.Background())
	if p := getCurrentPriorityPlan(planCmd, root); p != nil {
		t.Logf("getCurrentPriorityPlan: %+v", p)
	}
}

func TestWave2SystemBatchI_DashboardDataCellsAndStarterRemove(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	dashCmd := NewDashboardCmd()
	dashOut := bindWave2SystemCmd(dashCmd, root, "table")
	if err := runDashboard(dashCmd, nil); err != nil || !strings.Contains(dashOut.String(), "THE SITUATION ROOM") {
		t.Fatalf("runDashboard table: err=%v out=%q", err, dashOut.String())
	}
	dashJSON := NewDashboardCmd()
	bindWave2SystemCmd(dashJSON, root, "json")
	if err := runDashboard(dashJSON, nil); err != nil {
		t.Fatalf("runDashboard json: %v", err)
	}

	if sum := loadAgentFeedBindingsSummary(context.Background(), root); sum != nil {
		if foot := formatAgentFeedBindingsFooter(sum); foot == "" {
			t.Log("empty footer for 0 feeds")
		}
	}
	if _, err := resolveStarterRemoveReason("too short"); err == nil {
		t.Fatal("expected short reason-code error")
	}
	srCmd := NewStarterRemoveCmd()
	bindWave2SystemCmd(srCmd, root, "json")
	if err := srCmd.Flags().Set("dry-run", "true"); err != nil {
		t.Fatalf("set dry-run: %v", err)
	}
	if err := runStarterRemove(srCmd, nil); err != nil {
		t.Fatalf("runStarterRemove dry-run: %v", err)
	}
	srLive := NewStarterRemoveCmd()
	bindWave2SystemCmd(srLive, root, "table")
	if err := runStarterRemove(srLive, nil); err != nil {
		t.Fatalf("runStarterRemove live empty: %v", err)
	}
}
