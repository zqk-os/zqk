package community

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSeatedCommunityKernel(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	if seatedCommunityKernel(empty) {
		t.Fatalf("empty dir must not look seated")
	}
	kernel := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(kernel, paths.ProjectDataDir, paths.ProcessSubdir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if !seatedCommunityKernel(kernel) {
		t.Fatalf("dir with .zqk/process must look seated")
	}
	envOnly := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(envOnly, ".env"), []byte("ZQK_PROJECT_ROOT=/tmp/example\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if !seatedCommunityKernel(envOnly) {
		t.Fatalf("dir with .env must look seated")
	}
}

// Product checkout the community TPM owns. Studio sync must not target this.
const publicCandidateProductDirName = "zqk-public-candidate"

// Disposable studio export. sync-public-candidate.sh defaults here.
const publicCandidateExportDirName = "zqk-public-candidate-export"

// seatedCommunityKernel reports a dest that is a live kernel, not a disposable export.
func seatedCommunityKernel(dir string) bool {
	if dir == "" {
		return false
	}
	if fileutil.Exists(filepath.Join(dir, paths.ProjectDataDir, paths.ProcessSubdir)) {
		return true
	}
	return fileutil.Exists(filepath.Join(dir, ".env"))
}

func siblingNamed(studioRoot, name string) string {
	return filepath.Join(filepath.Dir(studioRoot), name)
}

// publicCandidateFixture returns the studio export tree, never the TPM product checkout.
func publicCandidateFixture(t *testing.T) string {
	t.Helper()
	root := paths.ResolveProjectRoot(".")
	product := siblingNamed(root, publicCandidateProductDirName)
	dir := zqkenv.PublicCandidateDir().Get()
	if dir == "" {
		dir = siblingNamed(root, publicCandidateExportDirName)
	}
	if filepath.Clean(dir) == filepath.Clean(product) {
		t.Skipf("refusing fixture %s: that path is the community product checkout, not the export", dir)
	}
	if !fileutil.Exists(dir) {
		t.Skipf("no studio export at %s (run sync-public-candidate.sh; dest is not %s)", dir, product)
	}
	if seatedCommunityKernel(dir) {
		t.Skipf("skipping: %s is a seated kernel (.zqk/process or .env), not a disposable export", dir)
	}
	return dir
}
