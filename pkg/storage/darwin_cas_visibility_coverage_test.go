package storage

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDarwinCASVisibility_PostFlushSkipsIrrelevantInputs(t *testing.T) {
	if err := PostFlushDarwinCASVisibilityIfNeededForTest(context.Background(), "", []string{objects.KindBacklogItem}); err != nil {
		t.Fatalf("empty project root should skip visibility wait: %v", err)
	}
	if runtime.GOOS != "darwin" {
		if err := PostFlushDarwinCASVisibilityIfNeededForTest(context.Background(), t.TempDir(), []string{objects.KindBacklogItem}); err != nil {
			t.Fatalf("non-darwin platforms should skip visibility wait: %v", err)
		}
	}
	if err := PostFlushDarwinCASVisibilityIfNeededForTest(context.Background(), t.TempDir(), []string{""}); err != nil {
		t.Fatalf("empty kind should be skipped: %v", err)
	}
}

func TestDarwinCASVisibility_UnknownKindReturnsImmediately(t *testing.T) {
	err := DarwinWaitCASKindVisibleForTest(context.Background(), t.TempDir(), "not_a_real_kind_for_visibility", time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("kind without a directory should return immediately: %v", err)
	}
}

func TestDarwinCASVisibility_MissingDirectoryTimesOut(t *testing.T) {
	err := DarwinWaitCASKindVisibleForTest(context.Background(), t.TempDir(), objects.KindBacklogItem, time.Now().Add(20*time.Millisecond))
	if err == nil {
		t.Fatal("missing kind directory should time out")
	}
	if !strings.Contains(err.Error(), objects.KindBacklogItem) {
		t.Errorf("timeout error %q does not name kind %s", err, objects.KindBacklogItem)
	}
}

func TestDarwinCASVisibility_CancelledContextStopsWait(t *testing.T) {
	root := t.TempDir()
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	if err := fileutil.MkdirAll(kindDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := DarwinWaitCASKindVisibleForTest(ctx, root, objects.KindBacklogItem, time.Now().Add(time.Second))
	if err == nil {
		t.Fatal("cancelled context should stop the visibility wait")
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("error %q does not report cancellation", err)
	}
}

func TestDarwinCASVisibility_EmptyIndexIsVisible(t *testing.T) {
	root := t.TempDir()
	kind := objects.KindBacklogItem
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind(kind))
	if err := fileutil.MkdirAll(kindDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(kindDir, "."+kind+".index")
	if err := fileutil.WriteStandardFile(indexPath, []byte(`{"mappings":{}}`)); err != nil {
		t.Fatal(err)
	}
	if err := DarwinWaitCASKindVisibleForTest(context.Background(), root, kind, time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("empty index should be treated as visible: %v", err)
	}
}

func TestDarwinSleepPoll_ReturnsCancellationAndCompletes(t *testing.T) {
	var nilCtx context.Context
	if err := DarwinSleepPollForTest(nilCtx, time.Millisecond); err != nil {
		t.Fatalf("nil context poll failed: %v", err)
	}
	if err := DarwinSleepPollForTest(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("active context poll failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := DarwinSleepPollForTest(ctx, time.Second); err == nil {
		t.Fatal("cancelled context should interrupt polling")
	}
}

func TestDarwinKindDirYAMLFingerprint_IncludesVisibleYAMLFiles(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"bucket/one.yaml":           "id: BLI-1\n",
		"bucket/two.YAML":           "id: BLI-2\nlonger: value\n",
		"bucket/.hidden.yaml":       "id: hidden\n",
		"bucket/notes.txt":          "ignored\n",
		"a/b/c/deep.yaml":           "id: deep\n",
		"bucket/._appledouble.yaml": "id: sidecar\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	fp, err := DarwinKindDirYAMLFingerprintForTest(dir)
	if err != nil {
		t.Fatalf("fingerprint failed: %v", err)
	}
	if !strings.Contains(fp, filepath.Join("bucket", "one.yaml")+":") {
		t.Errorf("fingerprint %q missing one.yaml", fp)
	}
	if !strings.Contains(fp, filepath.Join("bucket", "two.YAML")+":") {
		t.Errorf("fingerprint %q missing two.YAML", fp)
	}
	for _, excluded := range []string{".hidden.yaml", "notes.txt", "deep.yaml", "._appledouble.yaml"} {
		if strings.Contains(fp, excluded) {
			t.Errorf("fingerprint %q should exclude %s", fp, excluded)
		}
	}

	if _, err := DarwinKindDirYAMLFingerprintForTest(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing directory should return an error")
	}
}

func TestDarwinKindDirYAMLFingerprintStable_DetectsStableListing(t *testing.T) {
	dir := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "object.yaml"), []byte("id: BLI-1\n")); err != nil {
		t.Fatal(err)
	}
	if err := DarwinWaitKindDirYAMLFingerprintStableForTest(context.Background(), dir, time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("stable directory listing should succeed: %v", err)
	}

	if err := DarwinWaitKindDirYAMLFingerprintStableForTest(context.Background(), filepath.Join(dir, "missing"), time.Now().Add(20*time.Millisecond)); err == nil {
		t.Fatal("missing directory should time out")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := DarwinWaitKindDirYAMLFingerprintStableForTest(ctx, dir, time.Now().Add(time.Second)); err == nil {
		t.Fatal("cancelled context should stop fingerprint wait")
	}
}
