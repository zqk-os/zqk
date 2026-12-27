package diskmaint

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var testNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

func writeAged(t *testing.T, path string, size int, age time.Duration) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := fileutil.WriteFile(path, []byte(strings.Repeat("x", size)), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	stamp := testNow.Add(-age)
	if err := fileutil.Chtimes(path, stamp, stamp); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := fileutil.Lstat(path)
	return err == nil
}

func entryName(prefix byte, suffix string) string {
	return strings.Repeat(string(prefix), 64) + suffix
}

type fakeCache struct {
	dir      string
	old      []string
	recent   []string
	foreign  []string
	oldBytes int64
}

func newFakeGoCache(t *testing.T, marker string) fakeCache {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "go-build")
	fc := fakeCache{dir: dir}
	writeAged(t, filepath.Join(dir, "README"), 0, 400*time.Hour)
	if err := fileutil.WriteFile(filepath.Join(dir, "README"), []byte(marker+"\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"trim.txt", "testexpire.txt", "fuzz/pkg/old-corpus", filepath.Join("0a", "not-an-entry"), filepath.Join("zz", entryName('a', "-a"))} {
		writeAged(t, filepath.Join(dir, rel), 10, 400*time.Hour)
		fc.foreign = append(fc.foreign, filepath.Join(dir, rel))
	}
	for i, sub := range []string{"0a", "ff"} {
		oldA := filepath.Join(dir, sub, entryName("ab"[i], "-a"))
		oldD := filepath.Join(dir, sub, entryName("cd"[i], "-d"))
		fresh := filepath.Join(dir, sub, entryName("ef"[i], "-d"))
		writeAged(t, oldA, 100, 72*time.Hour)
		writeAged(t, oldD, 1000, 49*time.Hour)
		writeAged(t, fresh, 500, 47*time.Hour)
		fc.old = append(fc.old, oldA, oldD)
		fc.recent = append(fc.recent, fresh)
		fc.oldBytes += 1100
	}
	return fc
}

const goCacheMarker = "This directory holds cached build artifacts from the Go build system."

func TestTrimCache_RemovesOnlyEntriesUnusedWithinLimit(t *testing.T) {
	fc := newFakeGoCache(t, goCacheMarker)
	res := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, testNow.Add(-48*time.Hour), false)
	if res.Error != "" {
		t.Fatalf("TrimCache error: %s", res.Error)
	}
	if res.Entries != 4 || res.Bytes != fc.oldBytes {
		t.Fatalf("removed %d entries / %d bytes, want 4 / %d", res.Entries, res.Bytes, fc.oldBytes)
	}
	for _, p := range fc.old {
		if exists(t, p) {
			t.Errorf("stale entry kept: %s", p)
		}
	}
	for _, p := range append(fc.recent, fc.foreign...) {
		if !exists(t, p) {
			t.Errorf("entry that must survive was removed: %s", p)
		}
	}
}

func TestTrimCache_DryRunRemovesNothingAndReportsSamePlan(t *testing.T) {
	fc := newFakeGoCache(t, goCacheMarker)
	cutoff := testNow.Add(-48 * time.Hour)
	dry := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, cutoff, true)
	for _, p := range fc.old {
		if !exists(t, p) {
			t.Fatalf("dry run removed %s", p)
		}
	}
	real := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, cutoff, false)
	if dry.Entries != real.Entries || dry.Bytes != real.Bytes || !dry.DryRun || real.DryRun {
		t.Fatalf("dry-run plan %+v differs from real run %+v", dry, real)
	}
}

func TestTrimCache_GolangciLintLayoutIsAccepted(t *testing.T) {
	fc := newFakeGoCache(t, "This directory holds cached build artifacts from golangci-lint.")
	res := TrimCache(t.Context(), CategoryGolangciLintCache, fc.dir, testNow.Add(-48*time.Hour), false)
	if res.Error != "" || res.Entries != 4 {
		t.Fatalf("golangci-lint cache trim: %+v", res)
	}
}

func TestTrimCache_RefusesDirectoryWithoutCacheMarker(t *testing.T) {
	fc := newFakeGoCache(t, "Some other README")
	res := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, testNow.Add(-48*time.Hour), false)
	if res.Error == "" || res.Entries != 0 {
		t.Fatalf("expected refusal, got %+v", res)
	}
	for _, p := range fc.old {
		if !exists(t, p) {
			t.Fatalf("refused cache was modified: %s", p)
		}
	}
}

func chmodT(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := fileutil.Chmod(path, mode); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := fileutil.Chmod(path, paths.DirPerm755); err != nil {
			t.Errorf("restore %s: %v", path, err)
		}
	})
}

func TestTrimCache_RefusesRelativeEmptyOrUnmarkedPaths(t *testing.T) {
	for _, dir := range []string{"", "relative/go-build", t.TempDir()} {
		res := TrimCache(t.Context(), CategoryGoBuildCache, dir, testNow, false)
		if !strings.Contains(res.Error, "not a Go-style build cache") || res.Entries != 0 {
			t.Errorf("TrimCache(%q) = %+v, want refusal", dir, res)
		}
	}
}

func TestTrimCache_StopsWhenContextEnds(t *testing.T) {
	fc := newFakeGoCache(t, goCacheMarker)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := TrimCache(ctx, CategoryGoBuildCache, fc.dir, testNow.Add(-48*time.Hour), false)
	if !strings.Contains(res.Error, "canceled") || res.Entries != 0 || !exists(t, fc.old[0]) {
		t.Fatalf("cancelled trim must remove nothing and report why: %+v", res)
	}
}

func TestTrimCache_CountsUnreadableAndUndeletableEntriesAsFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	fc := newFakeGoCache(t, goCacheMarker)
	chmodT(t, filepath.Join(fc.dir, "0a"), 0o000)
	chmodT(t, filepath.Join(fc.dir, "ff"), 0o555)
	res := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, testNow.Add(-48*time.Hour), false)
	// 0a cannot be listed (1 failure); ff lists but its two stale entries cannot be unlinked.
	if res.Failures != 3 || res.Entries != 0 || res.Error != "" {
		t.Fatalf("want 3 failures and nothing removed, got %+v", res)
	}
	if !exists(t, filepath.Join(fc.dir, "ff", entryName('b', "-a"))) {
		t.Fatal("undeletable entry disappeared")
	}
}

func TestTrimCache_UnlistableCacheRootIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	fc := newFakeGoCache(t, goCacheMarker)
	chmodT(t, fc.dir, 0o300)
	res := TrimCache(t.Context(), CategoryGoBuildCache, fc.dir, testNow.Add(-48*time.Hour), false)
	if res.Error == "" || res.Entries != 0 {
		t.Fatalf("unlistable cache root must be reported: %+v", res)
	}
}

func TestResolveCacheDirs_FallsBackToGoEnvAndUserCacheDir(t *testing.T) {
	r := cacheResolver{
		getenv:   func(string) string { return "" },
		goEnv:    func(key string) (string, error) { return "/from/go-env/" + key, nil },
		cacheDir: func() (string, error) { return "", errors.New("no home") },
	}
	if got := r.goBuild(""); got != "/from/go-env/GOCACHE" {
		t.Fatalf("go env fallback = %q", got)
	}
	if got := r.golangciLint("/configured/lint"); got != "/configured/lint" {
		t.Fatalf("configured lint dir ignored: %q", got)
	}
	if got := r.golangciLint(""); got != "" {
		t.Fatalf("unknown user cache dir must disable lint trimming, got %q", got)
	}
}

func TestDefaultCacheResolver_ReadsEnvironmentAndGoEnv(t *testing.T) {
	goCache, lintCache := t.TempDir(), t.TempDir()
	t.Setenv("GOCACHE", goCache)
	t.Setenv("GOLANGCI_LINT_CACHE", lintCache)
	r := defaultCacheResolver()
	if got := r.goBuild(""); got != goCache {
		t.Fatalf("GOCACHE = %q, want %q", got, goCache)
	}
	if got := r.golangciLint(""); got != lintCache {
		t.Fatalf("GOLANGCI_LINT_CACHE = %q, want %q", got, lintCache)
	}
	if got, err := runGoEnv("GOOS"); err != nil || got != runtime.GOOS {
		t.Fatalf("runGoEnv(GOOS) = %q, %v", got, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := runGoEnv("GOOS"); err == nil {
		t.Fatal("runGoEnv must fail when go is not on PATH")
	}
}

func TestResolveCacheDirs_PreferConfigThenEnvironment(t *testing.T) {
	env := map[string]string{"GOCACHE": "/env/go-build", "GOLANGCI_LINT_CACHE": "/env/lint"}
	r := cacheResolver{
		getenv:   func(k string) string { return env[k] },
		goEnv:    func(string) (string, error) { t.Fatal("go env must not run when GOCACHE is set"); return "", nil },
		cacheDir: func() (string, error) { return "/user/cache", nil },
	}
	if got := r.goBuild("/configured"); got != "/configured" {
		t.Fatalf("configured dir ignored: %s", got)
	}
	if got := r.goBuild(""); got != "/env/go-build" {
		t.Fatalf("GOCACHE ignored: %s", got)
	}
	if got := r.golangciLint(""); got != "/env/lint" {
		t.Fatalf("GOLANGCI_LINT_CACHE ignored: %s", got)
	}
	env = map[string]string{"GOCACHE": "off"}
	if got := r.goBuild(""); got != "" {
		t.Fatalf("GOCACHE=off must disable trimming, got %s", got)
	}
	env = map[string]string{}
	if got := r.golangciLint(""); got != filepath.Join("/user/cache", "golangci-lint") {
		t.Fatalf("default lint dir = %s", got)
	}
}
