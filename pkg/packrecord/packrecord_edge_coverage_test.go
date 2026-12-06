package packrecord

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPackRecordEdgeCoverage_InstallLoadCopyAndValidName(t *testing.T) {
	t.Parallel()

	// Build a valid minimal pack source directory.
	src := t.TempDir()
	_ = fileutil.MkdirAll(filepath.Join(src, specSubdir), paths.DirPerm755)
	_ = fileutil.MkdirAll(filepath.Join(src, lifecycleSubdir), paths.DirPerm755)
	_ = fileutil.WriteStandardFile(filepath.Join(src, manifestName), []byte("name: demo-pack\nkinds:\n  - demo-kind\n"))
	_ = fileutil.WriteStandardFile(filepath.Join(src, specSubdir, "demo-kind.yaml"), []byte("ontology: demo-kind\n"))
	_ = fileutil.WriteStandardFile(filepath.Join(src, lifecycleSubdir, "demo-kind_lifecycle.yaml"), []byte("states:\n  - open\n"))

	// Install with empty projectRoot returns error.
	if _, err := Install(src, ""); err == nil {
		t.Fatalf("expected error for empty projectRoot")
	}

	// Install when projectRoot is a regular file fails copyVerified and cleans up.
	blocker := filepath.Join(t.TempDir(), "blocker")
	_ = fileutil.WriteStandardFile(blocker, []byte("x"))
	if _, err := Install(src, blocker); err == nil {
		t.Fatalf("expected Install error when projectRoot is a file")
	}

	// Load when .zqk/packs is a regular file returns error.
	badRoot := t.TempDir()
	_ = fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755)
	_ = fileutil.WriteStandardFile(filepath.Join(badRoot, paths.ProjectDataDir, storeDirName), []byte("x"))
	if err := Load(badRoot); err == nil {
		t.Fatalf("expected Load error when packs store is a regular file")
	}

	// copyFile error paths: missing src and existing dest (O_EXCL).
	tmp := t.TempDir()
	if err := copyFile(filepath.Join(tmp, "missing"), filepath.Join(tmp, "out")); err == nil {
		t.Fatalf("expected copyFile error for missing source")
	}
	srcFile := filepath.Join(tmp, "src.txt")
	destFile := filepath.Join(tmp, "dest.txt")
	_ = fileutil.WriteStandardFile(srcFile, []byte("hello"))
	_ = fileutil.WriteStandardFile(destFile, []byte("exists"))
	if err := copyFile(srcFile, destFile); err == nil {
		t.Fatalf("expected copyFile O_EXCL error when dest already exists")
	}

	// copyVerified error paths: blocked specSubdir, missing spec file, missing lifecycle file.
	m := Manifest{Name: "demo-pack", Kinds: []string{"demo-kind"}}
	if err := copyVerified(filepath.Join(tmp, "missing-src"), filepath.Join(tmp, "d1"), m); err == nil {
		t.Fatalf("expected copyVerified error for missing source spec")
	}
	// Source with spec but missing lifecycle file.
	partialSrc := t.TempDir()
	_ = fileutil.MkdirAll(filepath.Join(partialSrc, specSubdir), paths.DirPerm755)
	_ = fileutil.WriteStandardFile(filepath.Join(partialSrc, specSubdir, "demo-kind.yaml"), []byte("ontology: demo-kind\n"))
	if err := copyVerified(partialSrc, filepath.Join(tmp, "d2"), m); err == nil {
		t.Fatalf("expected copyVerified error for missing source lifecycle")
	}

	// validName edge cases.
	for _, bad := range []string{"", "-leading", "Upper", strings.Repeat("a", 64)} {
		if err := validName(bad); err == nil {
			t.Fatalf("expected validName error for %q", bad)
		}
	}
}
