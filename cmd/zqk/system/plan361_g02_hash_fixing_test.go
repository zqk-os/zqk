package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestPlan361G02FixImmutableObjectHash_ProviderAndForcePaths(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	filePath := filepath.Join(kindDir, "CRIT-IMM-1.yaml")
	plan361G02Write(t, filePath, "id: CRIT-IMM-1\nkind: criteria\ntitle: hashed\n")

	sp, err := createSystemStorageProvider(plan361G02Cmd().Context(), root)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}

	fixCtx := plan361G02FixCtx(root, filePath, "CRIT-IMM-1", "criteria")
	ok, msg := fixImmutableObjectHash(fixCtx, "criteria", "oldhash", true, sp)
	if ok {
		t.Fatalf("missing object Update must fail, msg=%q", msg)
	}

	fixCtx.Force = false
	ok, msg = fixImmutableObjectHash(fixCtx, "criteria", "oldhash", true, sp)
	if ok {
		t.Fatalf("non-force missing object must still fail, msg=%q", msg)
	}

	plan361G02IsolateUnresolvedRoot(t)
	emptyRootCtx := plan361G02FixCtx("", filePath, "CRIT-IMM-1", "criteria")
	ok, msg = fixImmutableObjectHash(emptyRootCtx, "criteria", "oldhash", false, nil)
	if ok || msg != "" {
		t.Fatalf("nil provider with unresolved root must fail, ok=%v msg=%q", ok, msg)
	}
}

func TestPlan361G02SelectRegistryAndFixHashViaRegistry(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	filePath := filepath.Join(kindDir, "CRIT-REG-1.yaml")
	plan361G02Write(t, filePath, "id: CRIT-REG-1\nkind: criteria\ntitle: registry\n")

	fixCtx := plan361G02FixCtx(root, filePath, "CRIT-REG-1", "criteria")
	cache := NewHashRegistryCache()
	fixCtx.HashRegistryCache = cache

	provided := storage.NewHashRegistry(fixCtx.Cmd.Context(), "criteria", kindDir)
	selected := selectRegistryForUpdate(fixCtx, "criteria", provided)
	if selected != provided {
		t.Fatal("non-bucketed provided registry must be reused")
	}

	ok, msg := fixHashViaRegistry(fixCtx, "criteria", "old", true, nil)
	if ok || msg != "" {
		t.Fatalf("nil registry must fail, ok=%v msg=%q", ok, msg)
	}

	missing := filepath.Join(kindDir, "CRIT-MISSING.yaml")
	fixCtx.FilePath = missing
	ok, msg = fixHashViaRegistry(fixCtx, "criteria", "old", false, provided)
	if ok || msg != "" {
		t.Fatalf("missing file must fail registry update, ok=%v msg=%q", ok, msg)
	}

	fixCtx.FilePath = filePath
	ok, msg = fixHashViaRegistry(fixCtx, "criteria", "old", true, provided)
	if !ok || !strings.Contains(msg, "hash mismatch resolved") {
		t.Fatalf("mismatch registry fix = ok=%v msg=%q", ok, msg)
	}
	ok, msg = fixHashViaRegistry(fixCtx, "criteria", "", false, provided)
	if !ok || !strings.Contains(msg, "Updated integrity hash") {
		t.Fatalf("missing-hash registry fix = ok=%v msg=%q", ok, msg)
	}
}
