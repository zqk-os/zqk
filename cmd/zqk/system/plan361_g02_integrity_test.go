package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestPlan361G02FixIntegrityIssue_RejectsUnknownAndUnknownKind(t *testing.T) {
	root := plan361G02Project(t)
	fixCtx := plan361G02FixCtx(root, "x.yaml", "CRIT-INT-1", "criteria")
	ok, msg := fixIntegrityIssue(fixCtx, Issue{Message: "unrelated finding"}, nil, nil)
	if ok || msg != "" {
		t.Fatalf("unrelated issue must be ignored, ok=%v msg=%q", ok, msg)
	}

	unknown := plan361G02FixCtx(root, "x.yaml", "NOT-A-KIND", "")
	unknown.Obj.Kind = ""
	unknown.Kind = ""
	ok, msg = fixIntegrityIssue(unknown, Issue{Message: "No integrity hash recorded"}, nil, nil)
	if ok || msg != "" {
		t.Fatalf("unknown kind must fail closed, ok=%v msg=%q", ok, msg)
	}
}

func TestPlan361G02ResolveAutoFixIsCASFile_FactoryAndFallback(t *testing.T) {
	root := plan361G02Project(t)
	fixCtx := plan361G02FixCtx(root, "x.yaml", "CRIT-INT-2", "criteria")

	if !resolveAutoFixIsCASFile(fixCtx, "criteria", nil) {
		t.Fatal("criteria file backend must report CAS")
	}

	prev := wave9StorageFactoryProvider
	wave9StorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory unavailable")
	}
	t.Cleanup(func() { wave9StorageFactoryProvider = prev })
	if !resolveAutoFixIsCASFile(fixCtx, "criteria", nil) {
		t.Fatal("factory failure must assume file/CAS backend")
	}
}

func TestPlan361G02FixCASIntegrityHashIssue_MismatchAndMissing(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	content := "id: CRIT-INT-3\nkind: criteria\ntitle: integrity\n"
	filePath := filepath.Join(kindDir, "CRIT-INT-3.yaml")
	plan361G02Write(t, filePath, content)
	fixCtx := plan361G02FixCtx(root, filePath, "CRIT-INT-3", "criteria")

	fixed, msg, handled := fixCASIntegrityHashIssue(fixCtx, "criteria", false, false, nil)
	if handled || fixed || msg != "" {
		t.Fatalf("neither mismatch nor missing must be unhandled, fixed=%v handled=%v msg=%q", fixed, handled, msg)
	}

	fixed, msg, handled = fixCASIntegrityHashIssue(fixCtx, "criteria", false, true, nil)
	if !handled {
		t.Fatal("missing hash must be handled")
	}
	if !fixed {
		t.Fatalf("missing hash on readable ID file must succeed, msg=%q", msg)
	}

	cas := wave3CASStoreProvider(kindDir, "criteria")
	if err := cas.Create("CRIT-INT-4", []byte("id: CRIT-INT-4\nkind: criteria\n")); err != nil {
		t.Fatalf("seed mismatch object: %v", err)
	}
	mismatchPath := filepath.Join(kindDir, "CRIT-INT-4.yaml")
	plan361G02Write(t, mismatchPath, "id: CRIT-INT-4\nkind: criteria\ntitle: drifted\n")
	mismatchCtx := plan361G02FixCtx(root, mismatchPath, "CRIT-INT-4", "criteria")
	fixed, msg, handled = fixCASIntegrityHashIssue(mismatchCtx, "criteria", true, false, nil)
	if !handled {
		t.Fatalf("hash mismatch must be handled, msg=%q", msg)
	}
	if !fixed {
		t.Fatalf("hash mismatch on drifted ID file must succeed, msg=%q", msg)
	}
	if !strings.Contains(msg, "CRIT-INT-4") {
		t.Fatalf("hash mismatch message must name the repaired object, msg=%q", msg)
	}
}

func TestPlan361G02FixIntegrityIssue_CASFailureAndDrift(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	missingPath := filepath.Join(kindDir, "CRIT-INT-5.yaml")
	fixCtx := plan361G02FixCtx(root, missingPath, "CRIT-INT-5", "criteria")

	ok, msg := fixIntegrityIssue(fixCtx, Issue{Message: "No integrity hash recorded"}, nil, nil)
	if !ok || msg == "" {
		t.Fatalf("missing file with nothing to index must skip cleanly, ok=%v msg=%q", ok, msg)
	}

	ok, msg = fixIntegrityIssue(fixCtx, Issue{Message: "CAS index out of sync"}, nil, nil)
	if ok || msg != "" {
		t.Fatalf("CAS drift without a readable file must fail, ok=%v msg=%q", ok, msg)
	}
}

func TestPlan361G02FixCASHashMismatchByStaleIndexRemoval_NoRootFallback(t *testing.T) {
	plan361G02IsolateUnresolvedRoot(t)
	fixCtx := plan361G02FixCtx("", "missing.yaml", "CRIT-INT-6", "criteria")
	fixed, msg, promote := fixCASHashMismatchByStaleIndexRemoval(fixCtx, "criteria", "abc", nil)
	if promote {
		t.Fatal("unresolved root must not promote to missing-hash")
	}
	if fixed || msg != "" {
		t.Fatalf("fallback without storage must fail, fixed=%v msg=%q", fixed, msg)
	}
}
