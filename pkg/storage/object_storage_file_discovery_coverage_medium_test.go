package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func discoveryCoverageStorage(t *testing.T) (*FileObjectStorage, string) {
	t.Helper()
	root := t.TempDir()
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, root)
	fs, err := NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	t.Cleanup(func() {
		_ = RunProjectTestTeardown(TempProjectTeardown(root, fs))
	})
	return fs, root
}

func discoveryCreateBacklog(t *testing.T, fs *FileObjectStorage, id, title string) {
	t.Helper()
	ctx := WithCLIOperation(context.Background())
	CreateCASVisible(t, fs, ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            id,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         title,
		objects.FieldKeyDescription:   "Discovery coverage object used to verify CAS index population.",
		objects.FieldKeyStatus:        "planned",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "")
}

func discoveryIndexHash(t *testing.T, fs *FileObjectStorage, kind, id string) string {
	t.Helper()
	cas, err := fs.getContentAddressableStorage(kind)
	if err != nil || cas == nil {
		t.Fatalf("CAS for %s: %v", kind, err)
	}
	hash, err := cas.GetHashForID(id)
	if err != nil {
		t.Fatalf("hash for %s: %v", id, err)
	}
	return hash
}

func hashFromPath(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func writeDiscoveryFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryCoverage_EnsureCASIndexFromPath(t *testing.T) {
	fs, _ := discoveryCoverageStorage(t)
	const id = "BLI-DISC-001"
	discoveryCreateBacklog(t, fs, id, "Index from path")

	path, err := fs.GetFilePathForObject(id, objects.KindBacklogItem)
	if err != nil {
		t.Fatalf("resolve path: %v", err)
	}
	wantHash := hashFromPath(path)
	if len(wantHash) != 64 {
		t.Fatalf("object path %q is not hash-named", path)
	}

	cas, err := fs.getContentAddressableStorage(objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	if err := cas.GetIndex().RemoveMapping(id); err != nil {
		t.Fatalf("remove mapping: %v", err)
	}

	for _, tc := range []struct {
		name string
		id   string
		kind string
		path string
	}{
		{"empty id", "", objects.KindBacklogItem, path},
		{"empty kind", id, "", path},
		{"empty path", id, objects.KindBacklogItem, ""},
		{"kind mismatch", id, objects.KindGoal, path},
		{"non hash filename", id, objects.KindBacklogItem, filepath.Join(filepath.Dir(path), id+".yaml")},
		{"missing hash file", id, objects.KindBacklogItem, filepath.Join(filepath.Dir(path), strings.Repeat("a", 64)+".yaml")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if fs.EnsureCASIndexFromPath(tc.id, tc.kind, tc.path) {
				t.Errorf("EnsureCASIndexFromPath(%s) = true, want false", tc.name)
			}
		})
	}

	if !fs.EnsureCASIndexFromPath(id, objects.KindBacklogItem, path) {
		t.Fatal("EnsureCASIndexFromPath should index an existing hash-named object file")
	}
	if got := discoveryIndexHash(t, fs, objects.KindBacklogItem, id); got != wantHash {
		t.Errorf("indexed hash = %q, want %q", got, wantHash)
	}
	obj, err := fs.Read(context.Background(), pkgctx.NewSystemSecurityContext(), id)
	if err != nil {
		t.Fatalf("read after index restore: %v", err)
	}
	if obj[objects.FieldKeyID] != id {
		t.Errorf("read id = %v, want %s", obj[objects.FieldKeyID], id)
	}
}

func TestDiscoveryCoverage_EnsureCASIndexFromPaths(t *testing.T) {
	fs, root := discoveryCoverageStorage(t)
	const (
		first  = "BLI-DISC-010"
		second = "BLI-DISC-011"
	)
	discoveryCreateBacklog(t, fs, first, "First path")
	discoveryCreateBacklog(t, fs, second, "Second path")

	firstPath, err := fs.GetFilePathForObject(first, objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	secondPath, err := fs.GetFilePathForObject(second, objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}

	if err := fs.EnsureCASIndexFromPaths(objects.KindBacklogItem, nil); err != nil {
		t.Errorf("empty mapping set = %v", err)
	}

	cas, err := fs.getContentAddressableStorage(objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	if err := cas.GetIndex().RemoveMapping(first); err != nil {
		t.Fatal(err)
	}
	if err := cas.GetIndex().RemoveMapping(second); err != nil {
		t.Fatal(err)
	}

	draftPath := filepath.Join(ObjectDraftPlaneRoot(root), filepath.Base(secondPath))
	writeDiscoveryFile(t, draftPath, "id: "+second+"\nkind: backlog_item\n")

	err = fs.EnsureCASIndexFromPaths(objects.KindBacklogItem, map[string]string{
		first:              firstPath,
		second:             draftPath,
		"GOAL-DISC-OTHER":  firstPath,
		"BLI-DISC-NONHASH": filepath.Join(filepath.Dir(firstPath), "BLI-DISC-NONHASH.yaml"),
		"BLI-DISC-STALE":   filepath.Join(filepath.Dir(firstPath), strings.Repeat("b", 64)+".yaml"),
	})
	if err != nil {
		t.Fatalf("EnsureCASIndexFromPaths: %v", err)
	}

	mappings := cas.GetIndex().SnapshotMappings()
	if got := mappings[first]; got != hashFromPath(firstPath) {
		t.Errorf("first mapping = %q, want %q", got, hashFromPath(firstPath))
	}
	for _, skipped := range []string{second, "GOAL-DISC-OTHER", "BLI-DISC-NONHASH", "BLI-DISC-STALE"} {
		if got, ok := mappings[skipped]; ok {
			t.Errorf("mapping %s = %q should have been skipped", skipped, got)
		}
	}

	// A second warm with the same paths sees the index already matching and leaves it unchanged.
	if err := fs.EnsureCASIndexFromPaths(objects.KindBacklogItem, map[string]string{first: firstPath}); err != nil {
		t.Fatalf("repeat warm: %v", err)
	}
	if got := cas.GetIndex().SnapshotMappings()[first]; got != hashFromPath(firstPath) {
		t.Errorf("mapping after repeat warm = %q, want %q", got, hashFromPath(firstPath))
	}
}

func TestDiscoveryCoverage_ScanPopulatesIndexAndPrefersNewerDuplicate(t *testing.T) {
	fs, _ := discoveryCoverageStorage(t)
	const id = "BLI-DISC-020"
	discoveryCreateBacklog(t, fs, id, "Scan original")

	path, err := fs.GetFilePathForObject(id, objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	kindDir := fs.GetKindDir(objects.KindBacklogItem)
	original, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	newerContent := strings.Replace(string(original), "Scan original", "Scan newer duplicate", 1)
	newerHash := CalculateSHA256Hash([]byte(newerContent))
	newerPath := filepath.Join(filepath.Dir(path), newerHash+".yaml")
	writeDiscoveryFile(t, newerPath, newerContent)
	future := time.Now().Add(2 * time.Hour)
	if err := fileutil.Chtimes(newerPath, future, future); err != nil {
		t.Fatalf("set modification time: %v", err)
	}

	// Files that are not CAS objects must not become index entries.
	writeDiscoveryFile(t, filepath.Join(kindDir, "notes.txt"), "not an object\n")
	writeDiscoveryFile(t, filepath.Join(kindDir, strings.Repeat("d", 64)+".yaml"), "kind: goal\nid: GOAL-DISC-WRONG\n")
	writeDiscoveryFile(t, filepath.Join(kindDir, strings.Repeat("e", 64)+".yaml"), "kind: backlog_item\n")

	cas, err := fs.getContentAddressableStorage(objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	if err := cas.GetIndex().RemoveMapping(id); err != nil {
		t.Fatal(err)
	}

	if err := fs.EnsureCASIndexPopulatedFromScan(context.Background(), objects.KindBacklogItem); err != nil {
		t.Fatalf("scan: %v", err)
	}
	mappings := cas.GetIndex().SnapshotMappings()
	if got := mappings[id]; got != newerHash {
		t.Errorf("duplicate id mapped to %q, want newer file hash %q", got, newerHash)
	}
	if _, ok := mappings["GOAL-DISC-WRONG"]; ok {
		t.Error("file whose kind differs from the scanned kind was indexed")
	}

	obj, err := fs.Read(context.Background(), pkgctx.NewSystemSecurityContext(), id)
	if err != nil {
		t.Fatalf("read scanned object: %v", err)
	}
	if obj[objects.FieldKeyTitle] != "Scan newer duplicate" {
		t.Errorf("title = %v, want content of the newer duplicate", obj[objects.FieldKeyTitle])
	}
}

func TestDiscoveryCoverage_ScanBucketedDirectoriesAndCancellation(t *testing.T) {
	fs, _ := discoveryCoverageStorage(t)
	const id = "BLI-DISC-030"
	discoveryCreateBacklog(t, fs, id, "Bucketed scan")
	path, err := fs.GetFilePathForObject(id, objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	content, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	kindDir := fs.GetKindDir(objects.KindBacklogItem)
	bucket := "coverage-bucket"
	bucketHash := strings.Repeat("f", 64)
	bucketPath := filepath.Join(kindDir, bucket, bucketHash+".yaml")
	bucketContent := strings.Replace(string(content), id, "BLI-DISC-031", 1)
	writeDiscoveryFile(t, bucketPath, bucketContent)

	if err := fs.EnsureCASIndexPopulatedFromScan(context.Background(), objects.KindBacklogItem); err != nil {
		t.Fatalf("bucketed scan: %v", err)
	}
	cas, err := fs.getContentAddressableStorage(objects.KindBacklogItem)
	if err != nil {
		t.Fatal(err)
	}
	if got := cas.GetIndex().SnapshotMappings()["BLI-DISC-031"]; got != bucketHash {
		t.Errorf("bucketed object mapping = %q, want %q", got, bucketHash)
	}
	if got := cas.GetIndex().SnapshotBucketKeys()["BLI-DISC-031"]; got != bucket && filepath.Dir(path) == kindDir {
		t.Errorf("bucket key = %q, want %q", got, bucket)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	best := map[string]casScanBest{}
	if scanCASDirEntries(ctx, kindDir, objects.KindBacklogItem, "", best) {
		t.Error("cancelled directory scan should report abort")
	}
	if err := fs.scanBucketedCASDirs(ctx, objects.KindBacklogItem, kindDir, best); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled bucket scan error = %v, want context.Canceled", err)
	}
	if scanCASDirEntries(context.Background(), filepath.Join(kindDir, "missing-subdir"), objects.KindBacklogItem, "", best) != true {
		t.Error("unreadable directory should be skipped without aborting")
	}
	if err := fs.scanBucketedCASDirs(context.Background(), objects.KindBacklogItem, filepath.Join(kindDir, "missing-kind"), best); err == nil {
		t.Error("missing kind directory should return an error")
	}
}

func TestDiscoveryCoverage_Helpers(t *testing.T) {
	fs, _ := discoveryCoverageStorage(t)
	if !(&FileObjectStorage{}).idBelongsToKind("BLI-DISC-040", objects.KindGoal) {
		t.Error("missing validator should accept any kind")
	}
	if fs.idBelongsToKind("BLI-DISC-040", objects.KindGoal) {
		t.Error("backlog item ID should not belong to goal kind")
	}
	if !fs.idBelongsToKind("BLI-DISC-040", objects.KindBacklogItem) {
		t.Error("backlog item ID should belong to backlog_item kind")
	}

	dir := t.TempDir()
	hash := strings.Repeat("1", 64)
	path := filepath.Join(dir, hash+".yaml")
	if casHashFileExistsAt(dir, path, hash) {
		t.Error("missing hash file reported as present")
	}
	writeDiscoveryFile(t, path, "id: BLI-DISC-041\n")
	if !casHashFileExistsAt(dir, path, hash) {
		t.Error("existing hash file reported as missing")
	}
	if !casHashFileExistsAt(dir, "", hash) {
		t.Error("hash lookup in kind directory should find the file")
	}

	if err := fs.EnsureCASIndexPopulatedFromScan(context.Background(), "scheduler_job"); err != nil && StreamStorageEnabledForKind("scheduler_job") {
		t.Errorf("stream-backed scan = %v", err)
	}
}
