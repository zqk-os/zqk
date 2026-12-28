package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPlan361G02RemoveOldKindFileIfCASReplacementExists(t *testing.T) {
	root := t.TempDir()
	kindDir := filepath.Join(root, "criteria")
	oldPath := filepath.Join(kindDir, "CRIT-OLD.yaml")
	newPath := filepath.Join(kindDir, strings.Repeat("a", 64)+".yaml")
	plan361G02Write(t, oldPath, "id: CRIT-OLD\n")
	plan361G02Write(t, newPath, "id: CRIT-OLD\n")

	removeOldKindFileIfCASReplacementExists(plan361G02Logger(), "CRIT-OLD", oldPath, newPath, kindDir)
	if fileutil.Exists(oldPath) {
		t.Fatal("old ID file must be removed after replacement exists")
	}

	dirOld := filepath.Join(kindDir, "CRIT-DIR.yaml")
	if err := fileutil.MkdirAll(dirOld, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	plan361G02Write(t, filepath.Join(dirOld, "nested.yaml"), "keep")
	removeOldKindFileIfCASReplacementExists(plan361G02Logger(), "CRIT-DIR", dirOld, newPath, kindDir)
	if !fileutil.Exists(dirOld) {
		t.Fatal("non-empty directory old path must be left in place when remove fails")
	}

	outside := filepath.Join(root, "outside.yaml")
	plan361G02Write(t, outside, "id: OUT\n")
	removeOldKindFileIfCASReplacementExists(plan361G02Logger(), "OUT", outside, newPath, kindDir)
	if !fileutil.Exists(outside) {
		t.Fatal("path outside kindDir must not be removed")
	}
}

func TestPlan361G02ResolveCASFixFilePathAndContent_LookupFallback(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	realPath := filepath.Join(kindDir, "CRIT-PATH-1.yaml")
	plan361G02Write(t, realPath, "id: CRIT-PATH-1\nkind: criteria\n")

	fixCtx := plan361G02FixCtx(root, filepath.Join(kindDir, "missing.yaml"), "CRIT-PATH-1", "criteria")
	gotPath, kind, content, err := resolveCASFixFilePathAndContent(root, fixCtx, "criteria")
	if err != nil {
		t.Fatalf("lookup fallback must read the discovered file: %v", err)
	}
	if gotPath != realPath || kind != "criteria" || !strings.Contains(string(content), "CRIT-PATH-1") {
		t.Fatalf("resolved path=%q kind=%q content=%q", gotPath, kind, content)
	}
}

func TestPlan361G02CASResolvers_NilProviderAndFactoryFallback(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))

	if casFromStorageProvider(nil, "criteria") != nil {
		t.Fatal("nil storage provider must yield nil CAS")
	}
	sp, err := createSystemStorageProvider(plan361G02Cmd().Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if casFromStorageProvider(sp, "not_a_cas_kind") != nil {
		t.Fatal("unknown kind must yield nil CAS")
	}

	if resolveCachedOrDirectCAS(root, "criteria", kindDir) == nil {
		t.Fatal("direct CAS provider must return a store")
	}
	if resolveCASForDriftFix(root, "criteria", kindDir, nil) == nil {
		t.Fatal("drift resolver must fall back to a CAS store")
	}

	fixCtx := plan361G02FixCtx(root, filepath.Join(kindDir, "CRIT-RES-1.yaml"), "CRIT-RES-1", "criteria")
	prev := wave3StorageFactoryProvider
	wave3StorageFactoryProvider = func(context.Context, string) (*storage.StorageFactory, error) {
		return nil, errors.New("no factory")
	}
	t.Cleanup(func() { wave3StorageFactoryProvider = prev })
	if resolveCASForMissingHashFix(fixCtx, root, "criteria", kindDir, nil) == nil {
		t.Fatal("missing-hash resolver must create CAS directly after factory failure")
	}
}

func TestPlan361G02FixCASIndexOutOfSync_ErrorPaths(t *testing.T) {
	plan361G02IsolateUnresolvedRoot(t)
	noRoot := plan361G02FixCtx("", "x.yaml", "CRIT-DRIFT-1", "criteria")
	ok, msg := fixCASIndexOutOfSync(noRoot, "criteria", nil)
	if ok || msg != "" {
		t.Fatalf("missing root must fail, ok=%v msg=%q", ok, msg)
	}

	root := plan361G02Project(t)
	missing := plan361G02FixCtx(root, filepath.Join(root, "nope.yaml"), "CRIT-DRIFT-2", "criteria")
	ok, msg = fixCASIndexOutOfSync(missing, "criteria", nil)
	if ok || msg != "" {
		t.Fatalf("unreadable file must fail, ok=%v msg=%q", ok, msg)
	}

	emptyPath := filepath.Join(root, "empty.yaml")
	plan361G02Write(t, emptyPath, "")
	emptyCtx := plan361G02FixCtx(root, emptyPath, "CRIT-DRIFT-3", "criteria")
	ok, msg = fixCASIndexOutOfSync(emptyCtx, "criteria", nil)
	if ok || msg != "" {
		t.Fatalf("empty file must fail, ok=%v msg=%q", ok, msg)
	}
}

func TestPlan361G02ScanAndLocateMissingCASObject(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := filepath.Join(datacell.ProcessPrimaryDir(root), objects.GetDirectoryFromKind("criteria"))
	if _, _, ok := scanCASBucketDirsForObject(filepath.Join(root, "absent"), "CRIT-SCAN-1"); ok {
		t.Fatal("missing kind dir must not find an object")
	}

	bucket := filepath.Join(kindDir, "ab")
	plan361G02Write(t, filepath.Join(bucket, "skip.txt"), "nope")
	plan361G02Write(t, filepath.Join(bucket, "bad.yaml"), "{")
	plan361G02Write(t, filepath.Join(bucket, "other.yaml"), "id: OTHER\nkind: criteria\n")
	want := filepath.Join(bucket, "found.yaml")
	plan361G02Write(t, want, "id: CRIT-SCAN-1\nkind: criteria\n")

	gotPath, content, ok := scanCASBucketDirsForObject(kindDir, "CRIT-SCAN-1")
	if !ok || gotPath != want || !strings.Contains(string(content), "CRIT-SCAN-1") {
		t.Fatalf("bucket scan path=%q ok=%v content=%q", gotPath, ok, content)
	}

	fixCtx := plan361G02FixCtx(root, filepath.Join(kindDir, "missing.yaml"), "CRIT-SCAN-1", "criteria")
	located, found := locateMissingCASObjectFile(root, fixCtx, "criteria")
	if !found || !strings.Contains(string(located), "CRIT-SCAN-1") {
		t.Fatalf("locate missing object found=%v content=%q", found, located)
	}
	if _, found = locateMissingCASObjectFile(root, fixCtx, "not_a_kind"); found {
		t.Fatal("unknown kind must not locate a file")
	}
}

func TestPlan361G02FixCASMissingHash_ErrorAndCleanupPaths(t *testing.T) {
	plan361G02IsolateUnresolvedRoot(t)
	noRoot := plan361G02FixCtx("", "x.yaml", "CRIT-MISS-1", "criteria")
	ok, msg := fixCASMissingHash(noRoot, "criteria", nil)
	if ok || msg != "" {
		t.Fatalf("missing root must fail, ok=%v msg=%q", ok, msg)
	}

	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	gone := plan361G02FixCtx(root, filepath.Join(kindDir, "gone.yaml"), "CRIT-MISS-2", "criteria")
	ok, msg = fixCASMissingHash(gone, "criteria", nil)
	if !ok || !strings.Contains(msg, "Skipped - file not found") {
		t.Fatalf("absent file with no index must skip, ok=%v msg=%q", ok, msg)
	}

	emptyPath := filepath.Join(kindDir, "CRIT-MISS-3.yaml")
	plan361G02Write(t, emptyPath, "")
	emptyCtx := plan361G02FixCtx(root, emptyPath, "CRIT-MISS-3", "criteria")
	ok, msg = fixCASMissingHash(emptyCtx, "criteria", nil)
	if ok || msg != "" {
		t.Fatalf("empty file must fail indexing, ok=%v msg=%q", ok, msg)
	}

	unknown := plan361G02FixCtx(root, emptyPath, "NOT-A-KIND", "")
	unknown.Obj.Kind = ""
	plan361G02Write(t, emptyPath, "id: NOT-A-KIND\n")
	ok, msg = fixCASMissingHash(unknown, "not_a_kind", nil)
	if ok || msg != "" {
		t.Fatalf("unknown kind directory must fail, ok=%v msg=%q", ok, msg)
	}
}

type plan361G02NilIndexCAS struct{}

func (plan361G02NilIndexCAS) GetIndex() *storage.IDIndex { return nil }

func (plan361G02NilIndexCAS) GetFilePathForID(string) (string, error) {
	return "", errors.New("plan361 g02: missing cas object")
}

func (plan361G02NilIndexCAS) Create(string, []byte, ...string) error {
	return errors.New("plan361 g02: missing cas object")
}

func (plan361G02NilIndexCAS) GetHashForID(string) (string, error) {
	return "", errors.New("plan361 g02: missing cas object")
}

func TestPlan361G02CASIndexHelpers_StaleAndNilIndex(t *testing.T) {
	fixCtx := plan361G02FixCtx(t.TempDir(), "x.yaml", "CRIT-IDX-1", "criteria")
	ok, msg := removeStaleCASIndexEntry(fixCtx, plan361G02NilIndexCAS{}, "criteria", "CRIT-IDX-1")
	if !ok || !strings.Contains(msg, "stale index entry") {
		t.Fatalf("nil index must still report stale file, ok=%v msg=%q", ok, msg)
	}

	already, alreadyMsg := checkExistingCASIndexEntry(fixCtx, plan361G02NilIndexCAS{}, "criteria", t.TempDir())
	if already || alreadyMsg != "" {
		t.Fatalf("nil index must not claim the object is indexed, ok=%v msg=%q", already, alreadyMsg)
	}
}

func TestPlan361G02IndexExistingHashBasedCASFile_RenameMismatch(t *testing.T) {
	root := plan361G02Project(t)
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind("criteria"))
	content := []byte("id: CRIT-HASHFILE-1\nkind: criteria\ntitle: rename\n")
	wrongHash := strings.Repeat("b", 64)
	wrongPath := filepath.Join(kindDir, wrongHash+".yaml")
	plan361G02Write(t, wrongPath, string(content))

	cas := wave3CASStoreProvider(kindDir, "criteria")
	fixCtx := plan361G02FixCtx(root, wrongPath, "CRIT-HASHFILE-1", "criteria")
	computed := storage.CalculateSHA256Hash(content)
	ok, msg := indexExistingHashBasedCASFile(fixCtx, cas, "criteria", wrongHash, computed)
	if !ok {
		t.Fatalf("hash-named file must index, msg=%q", msg)
	}
	correctPath := filepath.Join(kindDir, computed+".yaml")
	if !fileutil.Exists(correctPath) {
		t.Fatal("mismatched hash filename must be renamed to the computed hash")
	}
}
