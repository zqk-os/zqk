package packrecord

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeValidPackFixture(t *testing.T, dir, packName, kind string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Join(dir, specSubdir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specs: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, lifecycleSubdir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir lifecycles: %v", err)
	}
	manifest := "name: " + packName + "\nkinds:\n  - " + kind + "\n"
	if err := fileutil.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), paths.FilePerm644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	spec := "ontology: " + kind + "\n"
	if err := fileutil.WriteFile(filepath.Join(dir, specSubdir, kind+".yaml"), []byte(spec), paths.FilePerm644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	life := "initial: draft\n"
	if err := fileutil.WriteFile(filepath.Join(dir, lifecycleSubdir, kind+"_lifecycle.yaml"), []byte(life), paths.FilePerm644); err != nil {
		t.Fatalf("write lifecycle: %v", err)
	}
}

func TestInstall_EmptyProjectRootAndCopyFailureCleanup(t *testing.T) {
	src := t.TempDir()
	writeValidPackFixture(t, src, "edgepack1", "widget1")

	if _, err := Install(src, ""); err == nil || !strings.Contains(err.Error(), "project root is empty") {
		t.Fatalf("expected empty project root error, got: %v", err)
	}

	// Block store directory creation by placing a regular file where .zqk/installed-packs belongs.
	root := t.TempDir()
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, storeDirName), []byte("not-a-dir"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	if _, err := Install(src, root); err == nil {
		t.Fatal("expected Install to fail when store path is a regular file")
	}
}

func TestLoad_ErrorAndSkipBranches(t *testing.T) {
	// Store path is a regular file -> non-IsNotExist ReadDir error.
	rootFileStore := t.TempDir()
	zqkDir := filepath.Join(rootFileStore, paths.ProjectDataDir)
	if err := fileutil.MkdirAll(zqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(zqkDir, storeDirName), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatalf("write store blocker: %v", err)
	}
	if err := Load(rootFileStore); err == nil {
		t.Fatal("expected Load error when store path is a regular file")
	}

	// Store contains a non-dir entry, a bucket with a non-dir entry, and a pack dir missing kindpack.yaml.
	rootSkip := t.TempDir()
	store := filepath.Join(rootSkip, paths.ProjectDataDir, storeDirName)
	bucketDir := filepath.Join(store, "a")
	orphanPack := filepath.Join(bucketDir, "orphan")
	if err := fileutil.MkdirAll(orphanPack, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir orphanPack: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(store, "stray.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write stray store file: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(bucketDir, "stray.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write stray bucket file: %v", err)
	}
	if err := Load(rootSkip); err != nil {
		t.Fatalf("Load with skippable entries failed: %v", err)
	}
}

func TestCopyVerifiedAndCopyFile_ErrorBranches(t *testing.T) {
	src := t.TempDir()
	writeValidPackFixture(t, src, "copypack2", "item2")
	manifest := Manifest{Name: "copypack2", Kinds: []string{"item2"}}

	// Missing source spec file -> copyFile fails during spec copy.
	missingSpecSrc := t.TempDir()
	dest1 := filepath.Join(t.TempDir(), "d1")
	if err := copyVerified(missingSpecSrc, dest1, manifest); err == nil {
		t.Fatal("expected copyVerified error for missing spec file")
	}

	// Spec exists, lifecycle missing -> copyFile fails during lifecycle copy.
	missingLifeSrc := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(missingLifeSrc, specSubdir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specs: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(missingLifeSrc, specSubdir, "item2.yaml"), []byte("ontology: item2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	dest2 := filepath.Join(t.TempDir(), "d2")
	if err := copyVerified(missingLifeSrc, dest2, manifest); err == nil {
		t.Fatal("expected copyVerified error for missing lifecycle file")
	}

	// Blocker file at lifecycleSubdir -> second MkdirAll fails.
	dest3 := filepath.Join(t.TempDir(), "d3")
	if err := fileutil.MkdirAll(dest3, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir dest3: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dest3, lifecycleSubdir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatalf("write lifecycle blocker: %v", err)
	}
	if err := copyVerified(src, dest3, manifest); err == nil {
		t.Fatal("expected copyVerified error when lifecycleSubdir is a regular file")
	}

	// copyFile destination already exists -> O_EXCL fails.
	srcFile := filepath.Join(src, manifestName)
	existingDest := filepath.Join(t.TempDir(), "exists.yaml")
	if err := fileutil.WriteFile(existingDest, []byte("old"), paths.FilePerm644); err != nil {
		t.Fatalf("write existingDest: %v", err)
	}
	if err := copyFile(srcFile, existingDest); err == nil {
		t.Fatal("expected copyFile error when destination already exists")
	}
}

func TestValidName_LeadingHyphenDigitsAndLength(t *testing.T) {
	if err := validName("-leading"); err == nil {
		t.Fatal("expected error for leading hyphen")
	}
	if err := validName("a" + strings.Repeat("b", 63)); err == nil {
		t.Fatal("expected error for >63 char name")
	}
	if err := validName("pack-2"); err != nil {
		t.Fatalf("expected valid name with hyphen and digit, got: %v", err)
	}
	if err := validName("BadCase"); err == nil {
		t.Fatal("expected error for uppercase letters")
	}
}
