package system

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestPlan361G02ShouldProcessIssue_GuardsAndAllowlist(t *testing.T) {
	hashIssue := Issue{Message: "Hash mismatch detected for CRIT-1", AutoFixable: false}
	if shouldProcessIssue(hashIssue, &AutoFixContext{}) {
		t.Fatal("hash mismatch without --auto-fix/--force must be skipped")
	}

	dup := Issue{Message: "Duplicate object ID CRIT-1", AutoFixable: true}
	if !shouldProcessIssue(dup, &AutoFixContext{AutoFix: true}) {
		t.Fatal("duplicate object ID with AutoFixable must still be processed")
	}
	ghost := Issue{Category: "GhostRef", AutoFixable: true, Message: "dangling"}
	if shouldProcessIssue(ghost, &AutoFixContext{AutoFix: true}) {
		t.Fatal("GhostRef must stay gated")
	}

	tier4 := Issue{Tier: 4, Category: "recommendation", Message: "consider a title"}
	if !shouldProcessIssue(tier4, &AutoFixContext{AutoFix: true}) {
		t.Fatal("tier 4 issues must process under --auto-fix")
	}
	guided := Issue{Tier: 5, FixCommand: "zqk object update CRIT-1 --field title=x", Message: "needs title"}
	if !shouldProcessIssue(guided, &AutoFixContext{Force: true}) {
		t.Fatal("issues with FixCommand must process under --force")
	}
	if shouldProcessIssue(Issue{Tier: 5, Message: "advisory only"}, &AutoFixContext{AutoFix: true}) {
		t.Fatal("unmarked tier 5 issues must stay skipped")
	}
}

func TestPlan361G02GetOriginalHash_RegistryOutcomes(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	filePath := filepath.Join(kindDir, "CRIT-HASH-1.yaml")
	plan361G02Write(t, filePath, "id: CRIT-HASH-1\nkind: criteria\n")

	fixCtx := plan361G02FixCtx(root, filePath, "CRIT-HASH-1", "criteria")
	if got := getOriginalHash(filePath, "not_a_real_kind", fixCtx); got != "" {
		t.Fatalf("unknown kind must yield empty hash, got %q", got)
	}

	hashFile := filepath.Join(kindDir, ".criteria.hashes")
	plan361G02Write(t, hashFile, "{not-json")
	if got := getOriginalHash(filePath, "criteria", fixCtx); got != "" {
		t.Fatalf("corrupt registry must yield empty hash, got %q", got)
	}

	plan361G02Write(t, hashFile, `{"hashes":{"CRIT-HASH-1.yaml":"abc123"}}`)
	if got := getOriginalHash(filePath, "criteria", fixCtx); got != "abc123" {
		t.Fatalf("recorded hash = %q, want abc123", got)
	}

	missing := filepath.Join(kindDir, "CRIT-MISSING.yaml")
	if got := getOriginalHash(missing, "criteria", fixCtx); got != "" {
		t.Fatalf("unrecorded file must yield empty hash, got %q", got)
	}
}
