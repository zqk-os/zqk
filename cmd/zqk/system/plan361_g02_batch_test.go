package system

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestPlan361G02BatchFixHashMismatches_Guards(t *testing.T) {
	issues := []Issue{{Message: "Hash mismatch detected"}}
	if got := batchFixHashMismatches(&AutoFixContext{Logger: plan361G02Logger()}, nil, nil); len(got) != 0 {
		t.Fatalf("empty issues must return no fixes, got %v", got)
	}

	plan361G02IsolateUnresolvedRoot(t)
	noRoot := &AutoFixContext{
		Ctx:    plan361G02Ctx(""),
		Obj:    plan361G02Obj("CRIT-BATCH-1", "criteria"),
		Logger: plan361G02Logger(),
	}
	if got := batchFixHashMismatches(noRoot, issues, nil); len(got) != 0 {
		t.Fatalf("missing project root must return no fixes, got %v", got)
	}

	root := plan361G02Project(t)
	unknown := plan361G02FixCtx(root, "x.yaml", "NOT-A-KIND", "")
	unknown.Obj.Kind = ""
	unknown.Kind = ""
	if got := batchFixHashMismatches(unknown, issues, nil); len(got) != 0 {
		t.Fatalf("unknown kind must return no fixes, got %v", got)
	}
}

func TestPlan361G02BatchFixHashMismatches_RemovesStaleIndex(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	content := "id: CRIT-BATCH-2\nkind: criteria\ntitle: batch\n"
	hash := storage.CalculateSHA256Hash([]byte(content))
	hashPath := filepath.Join(kindDir, hash+".yaml")
	plan361G02Write(t, hashPath, content)

	cas := wave3CASStoreProvider(kindDir, "criteria")
	if err := cas.Create("CRIT-BATCH-2", []byte(content)); err != nil {
		t.Fatalf("seed CAS object: %v", err)
	}

	fixCtx := plan361G02FixCtx(root, hashPath, "CRIT-BATCH-2", "criteria")
	fixed := batchFixHashMismatches(fixCtx, []Issue{{Message: "Hash mismatch detected"}}, nil)
	if len(fixed) == 0 {
		t.Fatal("stale indexed object must produce a batch fix message")
	}
	if fixed[0] == "" {
		t.Fatal("batch fix message must describe the repaired object")
	}
}
