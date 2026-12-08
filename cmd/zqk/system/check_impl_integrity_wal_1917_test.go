package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestCheckIntegrity_DetectsConsistentCASRewriteAgainstLifecycleWAL_Issue1917 reproduces
// issue #1917: editing a CAS goal (status: active -> complete), renaming it to the new
// content hash, and patching .goal.index must be flagged as a Tier 1 integrity violation
// when the lifecycle WAL has not journaled the transition.
func TestCheckIntegrity_DetectsConsistentCASRewriteAgainstLifecycleWAL_Issue1917(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	defer lifecycle.InvalidateWALStatusCache(root)

	kind := "goal"
	goalID := "GOAL-1917-TEST-001"
	goalDir := filepath.Join(root, paths.ProjectDataDir, "process", "goals")
	if err := fileutil.MkdirAll(goalDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll goals: %v", err)
	}

	origContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Original Goal\nstatus: active\n")
	origHash := storage.CalculateSHA256Hash(origContent)
	origPath := filepath.Join(goalDir, origHash+".yaml")
	if err := fileutil.WriteFile(origPath, origContent, paths.FilePerm644); err != nil {
		t.Fatalf("write original CAS blob: %v", err)
	}

	cas := storage.NewContentAddressableStorage(goalDir, kind)
	if err := cas.GetIndex().SetMapping(goalID, origHash); err != nil {
		t.Fatalf("SetMapping original: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save original index: %v", err)
	}

	wal, err := lifecycle.NewLifecycleEventWAL(root)
	if err != nil {
		t.Fatalf("NewLifecycleEventWAL: %v", err)
	}
	defer func() { _ = wal.Close() }()
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         goalID,
		FromStatus: "conceptual",
		ToStatus:   "active",
	}); err != nil {
		t.Fatalf("Append initial WAL transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}

	ctx := cli.ContextForProjectRoot(root)

	// 1. Legitimate state passes with zero issues.
	origParsed := &parser.ParsedObject{ID: goalID, Kind: kind, Status: "active"}
	if issues, _ := checkIntegrityWithRegistryAndContent(ctx, origParsed, origPath, kind, origContent, nil, nil); len(issues) != 0 {
		t.Fatalf("expected 0 integrity issues for legitimate CAS object, got %#v", issues)
	}

	// 2. Consistent rewrite attack: change status active -> complete, write new hash blob, patch .goal.index.
	forgedContent := []byte("id: " + goalID + "\nkind: goal\ntitle: Original Goal\nstatus: complete\n")
	forgedHash := storage.CalculateSHA256Hash(forgedContent)
	forgedPath := filepath.Join(goalDir, forgedHash+".yaml")
	if err := fileutil.WriteFile(forgedPath, forgedContent, paths.FilePerm644); err != nil {
		t.Fatalf("write forged CAS blob: %v", err)
	}
	if err := cas.GetIndex().SetMapping(goalID, forgedHash); err != nil {
		t.Fatalf("SetMapping forged: %v", err)
	}
	if err := cas.GetIndex().Save(); err != nil {
		t.Fatalf("Save forged index: %v", err)
	}

	forgedParsed := &parser.ParsedObject{ID: goalID, Kind: kind, Status: "complete"}
	issues, _ := checkIntegrityWithRegistryAndContent(ctx, forgedParsed, forgedPath, kind, forgedContent, nil, nil)
	if len(issues) == 0 {
		t.Fatalf("expected Tier 1 WAL mismatch issue for consistent CAS rewrite, got 0 issues")
	}
	foundWALMismatch := false
	for _, iss := range issues {
		if iss.Tier == 1 && iss.Category == "integrity" && !iss.AutoFixable && strings.Contains(iss.Message, "Lifecycle WAL mismatch") {
			foundWALMismatch = true
			break
		}
	}
	if !foundWALMismatch {
		t.Fatalf("expected non-autofixable Tier 1 Lifecycle WAL mismatch issue, got %#v", issues)
	}

	// 3. Retained stale CAS blob (<origHash>.yaml) must NOT produce a Tier 1 WAL mismatch
	// (only the expected Tier 4 stale CAS version recommendation).
	staleIssues, _ := checkIntegrityWithRegistryAndContent(ctx, origParsed, origPath, kind, origContent, nil, nil)
	for _, iss := range staleIssues {
		if iss.Tier == 1 {
			t.Fatalf("stale retained CAS version must not raise Tier 1 WAL mismatch, got %#v", staleIssues)
		}
	}

	// 4. Once the transition is legitimately journaled in the WAL, the active CAS object passes.
	if err := wal.Append(&lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       kind,
		ID:         goalID,
		FromStatus: "active",
		ToStatus:   "complete",
	}); err != nil {
		t.Fatalf("Append legitimate complete transition: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("Sync WAL: %v", err)
	}

	if issues, _ := checkIntegrityWithRegistryAndContent(ctx, forgedParsed, forgedPath, kind, forgedContent, nil, nil); len(issues) != 0 {
		t.Fatalf("expected 0 integrity issues after legitimate WAL transition, got %#v", issues)
	}
}
