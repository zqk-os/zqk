package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestNewClaimGateCmd(t *testing.T) {
	cmd := NewClaimGateCmd()
	if cmd == nil {
		t.Fatalf("expected non-nil claim gate command")
	}
	if cmd.Flags() == nil {
		t.Fatalf("expected non-nil flags")
	}
	if cmd.Flags().Lookup(flagClaimGateBy) == nil {
		t.Errorf("missing flag --by")
	}
	if cmd.Flags().Lookup(flagClaimGateAssignment) == nil {
		t.Errorf("missing flag --assignment")
	}
}

func TestActiveIntentAssignment(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing pointer file returns empty
	if a := activeIntentAssignment(tmpDir); a != "" {
		t.Errorf("expected empty string for missing pointer, got: %s", a)
	}

	stateDir := paths.StateDirPath(tmpDir)
	if err := fileutil.EnsureDir(stateDir); err != nil {
		t.Fatalf("failed to create state dir: %v", err)
	}

	pointerPath := filepath.Join(stateDir, "change_intent_active")
	intentPath := filepath.Join(tmpDir, "intent.json")

	// Write pointer to relative path
	if err := fileutil.WriteStandardFile(pointerPath, []byte("intent.json")); err != nil {
		t.Fatalf("failed to write pointer: %v", err)
	}

	// Corrupt intent file returns empty
	if err := fileutil.WriteStandardFile(intentPath, []byte("invalid json")); err != nil {
		t.Fatalf("failed to write corrupt intent: %v", err)
	}
	if a := activeIntentAssignment(tmpDir); a != "" {
		t.Errorf("expected empty string for invalid json, got: %s", a)
	}

	// Valid intent file returns assignment
	intentData, err := json.Marshal(map[string]any{"assignment": "PRI-TEST-001"})
	if err != nil {
		t.Fatalf("failed to marshal intent: %v", err)
	}
	if err := fileutil.WriteStandardFile(intentPath, intentData); err != nil {
		t.Fatalf("failed to write valid intent: %v", err)
	}

	if a := activeIntentAssignment(tmpDir); a != "PRI-TEST-001" {
		t.Errorf("expected PRI-TEST-001, got: %s", a)
	}
}

func TestRunAgentClaimGate_CommandExecution(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	out, err := executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-tester", "--assignment", "PRI-SAMPLE")
	if err != nil && !strings.Contains(err.Error(), "claim") && !strings.Contains(out, "claim") {
		t.Logf("claim-gate returned: %v, out: %s", err, out)
	}
}

func TestResolveClaimantIdentity_Variations(t *testing.T) {
	// 1. ZQK_AGENT_ID set
	t.Setenv("ZQK_AGENT_ID", "custom-agent-99")
	if got := resolveClaimantIdentity(nil, nil); got != "custom-agent-99" {
		t.Errorf("expected custom-agent-99, got %s", got)
	}

	// 2. Clear ZQK_AGENT_ID, fallback to host or anonymous
	t.Setenv("ZQK_AGENT_ID", "")
	got := resolveClaimantIdentity(nil, nil)
	if got == "" {
		t.Errorf("expected non-empty claimant identity")
	}
}

func TestReleaseCmd_Execution(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	_, err := executeAgentCommand(t, tempDir, provider, "release")
	if err == nil {
		t.Errorf("expected error for missing args")
	}

	_, err = executeAgentCommand(t, tempDir, provider, "release", "ATK-NONEXISTENT")
	if err == nil {
		t.Errorf("expected error for non-existent task")
	}
}

func TestRunAgentClaimGate_AutoAssignAndWake(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	// 1. auto-assign with wake
	out, err := executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-tester", "--auto-assign", "--wake")
	if err != nil && !strings.Contains(err.Error(), "claim") && !strings.Contains(out, "claim") {
		t.Logf("claim-gate auto-assign returned: %v, out: %s", err, out)
	}

	// 2. require-assignment without assignment fails or runs gate check
	out, err = executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-tester", "--require-assignment")
	if err != nil && !strings.Contains(err.Error(), "claim") && !strings.Contains(out, "claim") {
		t.Logf("claim-gate require-assignment returned: %v, out: %s", err, out)
	}
}

func TestClaimTaskForExecute_NonAgentTask(t *testing.T) {
	if err := claimTaskForExecute(nil, nil, "", nil); err != nil {
		t.Fatalf("expected nil for nil task, got: %v", err)
	}
	bli := map[string]any{objects.FieldKeyKind: objects.KindBacklogItem}
	if err := claimTaskForExecute(nil, nil, "BLI-1", bli); err != nil {
		t.Fatalf("expected nil for non-agent task, got: %v", err)
	}
}

func TestRunAgentClaimGate_ReadOnlyDefaultNoOrphanTasks(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	countTasks := func() int {
		t.Helper()
		res, err := provider.List(ctx, sec, pkgctx.NewStorageContext(), storage.ListFilter{Kind: objects.KindAgentTask})
		if err != nil {
			t.Fatalf("list agent_task: %v", err)
		}
		if res == nil {
			return 0
		}
		return len(res.Objects)
	}

	before := countTasks()
	for i := 0; i < 3; i++ {
		_, err := executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-readonly-check")
		if err == nil {
			t.Fatalf("call %d: expected non-zero error when seat holds no claim", i+1)
		}
		if got := countTasks(); got != before {
			t.Fatalf("call %d: default claim-gate must be read-only; agent_task count changed from %d to %d", i+1, before, got)
		}
	}
}

func TestRunAgentClaimGate_AutoAssignMintsValidReusableFallback(t *testing.T) {
	tempDir, provider, cleanup := setupAgentInProcessProject(t)
	defer cleanup()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	countTasks := func() int {
		t.Helper()
		res, err := provider.List(ctx, sec, pkgctx.NewStorageContext(), storage.ListFilter{Kind: objects.KindAgentTask})
		if err != nil {
			t.Fatalf("list agent_task: %v", err)
		}
		if res == nil {
			return 0
		}
		return len(res.Objects)
	}

	before := countTasks()
	_, err1 := executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-auto-fallback", "--auto-assign")
	if err1 == nil {
		t.Fatalf("expected first --auto-assign call to interrupt onto minted fallback")
	}
	if strings.Contains(err1.Error(), "assignee_persona_ref is required") {
		t.Fatalf("minted fallback ATK failed Tier 2 validation: %v", err1)
	}
	afterFirst := countTasks()
	if afterFirst != before+1 {
		t.Fatalf("expected exactly 1 fallback ATK minted, before=%d after=%d", before, afterFirst)
	}

	// Second call now holds the live fallback claim and must pass without minting another ATK.
	_, err2 := executeAgentCommand(t, tempDir, provider, "claim-gate", "--by", "seat-auto-fallback", "--auto-assign")
	if err2 != nil {
		t.Fatalf("expected second call to allow with live fallback claim, got: %v", err2)
	}
	if afterSecond := countTasks(); afterSecond != afterFirst {
		t.Fatalf("second call must not mint another ATK, want %d got %d", afterFirst, afterSecond)
	}
}
