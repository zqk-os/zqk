package fileutil

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWalkUpFromCwd_MatchMissAndDeletedCwd(t *testing.T) {
	originalWD, err := Getwd()
	if err != nil {
		t.Fatalf("initial Getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := Chdir(originalWD); chErr != nil {
			t.Errorf("restore working directory %s: %v", originalWD, chErr)
		}
		ResetGetwdCache()
	})

	root := t.TempDir()
	markerDir := filepath.Join(root, "workspace")
	nestedDir := filepath.Join(markerDir, "a", "b")
	if err := MkdirAll(nestedDir, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll nested: %v", err)
	}
	markerFile := filepath.Join(markerDir, "MARKER.txt")
	if err := WriteStandardFile(markerFile, []byte("ok\n")); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	if err := Chdir(nestedDir); err != nil {
		t.Fatalf("Chdir nested: %v", err)
	}

	// Walks upward from nestedDir and finds markerDir.
	found := WalkUpFromCwd(func(dir string) (string, bool) {
		if Exists(filepath.Join(dir, "MARKER.txt")) {
			return dir, true
		}
		return "", false
	})
	wantMarker, err := filepath.EvalSymlinks(markerDir)
	if err != nil {
		t.Fatalf("EvalSymlinks markerDir: %v", err)
	}
	gotMarker, err := filepath.EvalSymlinks(found)
	if err != nil {
		t.Fatalf("EvalSymlinks found %q: %v", found, err)
	}
	if gotMarker != wantMarker {
		t.Fatalf("WalkUpFromCwd = %q (resolved %q), want %q", found, gotMarker, wantMarker)
	}

	// Unmatched walk reaches filesystem root and returns empty string.
	if got := WalkUpFromCwd(func(string) (string, bool) { return "", false }); got != "" {
		t.Fatalf("expected empty string on miss, got %q", got)
	}

	// Deleted working directory (with PWD cleared) exercises Getwd error paths across
	// cwd_cache, WalkUpFromCwd, findWorkspaceRoot, ValidateNoRepoStateMutation, and EnsureSymlink.
	t.Setenv("PWD", "")
	ephemeral := filepath.Join(root, "ephemeral-cwd")
	if err := MkdirAll(ephemeral, StandardDirPerm); err != nil {
		t.Fatalf("MkdirAll ephemeral: %v", err)
	}
	if err := Chdir(ephemeral); err != nil {
		t.Fatalf("Chdir ephemeral: %v", err)
	}
	if err := Chmod(ephemeral, 0o000); err != nil {
		t.Fatalf("Chmod ephemeral: %v", err)
	}
	if err := Remove(ephemeral); err != nil {
		t.Fatalf("Remove ephemeral: %v", err)
	}
	ResetGetwdCache()

	if os.Geteuid() != 0 {
		if wd, wdErr := Getwd(); wdErr == nil {
			t.Fatalf("expected Getwd error after removing working directory, got %q", wd)
		}
		if got := WalkUpFromCwd(func(dir string) (string, bool) { return dir, true }); got != "" {
			t.Fatalf("expected empty WalkUpFromCwd when Getwd fails, got %q", got)
		}
		if got := findWorkspaceRoot("relative/nonexistent"); got != "" {
			t.Fatalf("expected empty findWorkspaceRoot under removed cwd, got %q", got)
		}
		if err := ValidateNoRepoStateMutation("relative/target", root, ""); err == nil || !strings.Contains(err.Error(), "resolve target path") {
			t.Fatalf("expected target path resolution error, got %v", err)
		}
		if err := ValidateNoRepoStateMutation(filepath.Join(root, "abs-target"), "relative/repo", ""); err == nil || !strings.Contains(err.Error(), "resolve repo root") {
			t.Fatalf("expected repo root resolution error, got %v", err)
		}

		// EnsureSymlink tolerates filepath.Abs failure on a relative targetPath and still creates the link.
		absLink := filepath.Join(root, "links", "rel-target-link")
		createdLink, linkErr := EnsureSymlink(absLink, "relative-target-name")
		if linkErr != nil {
			t.Fatalf("EnsureSymlink under removed cwd: %v", linkErr)
		}
		if createdLink != absLink {
			t.Fatalf("EnsureSymlink returned %q, want %q", createdLink, absLink)
		}
	}
}

func TestMaxObjectYAMLIO_ClampingAndCustomEnv(t *testing.T) {
	t.Cleanup(func() {
		objectYAMLIOOnce = sync.Once{}
		if got := ObjectYAMLIOLimit(); got < minMaxObjectYAMLIO || got > maxMaxObjectYAMLIO {
			t.Errorf("restored ObjectYAMLIOLimit = %d out of [%d, %d]", got, minMaxObjectYAMLIO, maxMaxObjectYAMLIO)
		}
	})

	cases := []struct {
		name string
		env  string
		want int
	}{
		{name: "below-min-clamps", env: "2", want: minMaxObjectYAMLIO},
		{name: "above-max-clamps", env: "256", want: maxMaxObjectYAMLIO},
		{name: "within-range", env: "24", want: 24},
	}
	for _, tc := range cases {
		t.Setenv(zqkenv.MaxObjectYAMLIO().Name(), tc.env)
		objectYAMLIOOnce = sync.Once{}
		if got := ObjectYAMLIOLimit(); got != tc.want {
			t.Fatalf("%s (env=%q): ObjectYAMLIOLimit = %d, want %d", tc.name, tc.env, got, tc.want)
		}
	}
}

func TestRepoWriteGuard_NonTestBrandFallbackAndNoMainRepo(t *testing.T) {
	// Ensure package cache is initialized before snapshotting/mutating it.
	if WorkspaceRootForTestIsolation() == "" {
		t.Fatal("expected non-empty workspace root in repository test run")
	}

	origRepo := cachedRepoRoot
	origMain := cachedMainRepoRoot
	origInTest := cachedIsInTest
	origBrand := brand.NamespacePrefix()
	t.Cleanup(func() {
		cachedRepoRoot = origRepo
		cachedMainRepoRoot = origMain
		cachedIsInTest = origInTest
		brand.SetNamespacePrefix(origBrand)
	})

	// Non-test mode bypasses repo write guards.
	cachedIsInTest = false
	if err := RepoWriteGuardError(filepath.Join(origRepo, ".zqk", "process", "x.yaml")); err != nil {
		t.Fatalf("expected nil RepoWriteGuardError when not in test mode, got %v", err)
	}
	if IsUnderProtectedRepoRoot(filepath.Join(origRepo, ".zqk", "process", "x.yaml")) {
		t.Fatal("expected IsUnderProtectedRepoRoot=false when not in test mode")
	}

	// Test mode without linked main repo reaches final nil return for safe path.
	cachedIsInTest = true
	cachedMainRepoRoot = ""
	safePath := filepath.Join(t.TempDir(), "safe.yaml")
	if err := RepoWriteGuardError(safePath); err != nil {
		t.Fatalf("expected nil RepoWriteGuardError for safe path without main repo, got %v", err)
	}

	// Non-default brand prefix still discovers workspace root via fallback .zqk directory.
	brand.SetNamespacePrefix("custombrand")
	wsRoot := t.TempDir()
	if err := MkdirAll(filepath.Join(wsRoot, defaultProjectDataDir), StandardDirPerm); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	nested := filepath.Join(wsRoot, "pkg", "sub")
	if err := MkdirAll(nested, StandardDirPerm); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if got := findWorkspaceRoot(nested); got != wsRoot {
		t.Fatalf("findWorkspaceRoot with custom brand = %q, want %q", got, wsRoot)
	}
}

func TestDeviceBoundaryErrors_SyncAndChmodFailures(t *testing.T) {
	t.Parallel()

	// fsync on /dev/null fails with EINVAL on Darwin and Linux, exercising SyncDir's syncErr branch.
	if err := SyncDir("/dev/null"); err == nil {
		t.Fatal("expected SyncDir(/dev/null) to return fsync error")
	}

	// On non-root POSIX systems, opening /dev/null for writing succeeds while Chmod fails with EPERM.
	if os.Geteuid() != 0 {
		if err := WriteStandardFile("/dev/null", []byte("probe")); err == nil {
			t.Fatal("expected WriteStandardFile(/dev/null) chmod error")
		}
		if f, err := OpenSecureTrunc("/dev/null"); err == nil {
			if closeErr := f.Close(); closeErr != nil {
				t.Errorf("close unexpected /dev/null handle: %v", closeErr)
			}
			t.Fatal("expected OpenSecureTrunc(/dev/null) chmod error")
		}
		if f, err := OpenAppend("/dev/null"); err == nil {
			if closeErr := f.Close(); closeErr != nil {
				t.Errorf("close unexpected /dev/null handle: %v", closeErr)
			}
			t.Fatal("expected OpenAppend(/dev/null) chmod error")
		}
	}
}
