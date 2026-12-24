package testdiscovery

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func createHermeticGoModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/hermetic\n\ngo 1.22\n",
		"pkg/ok/ok.go": `package ok

func Value() int { return 1 }
`,
		"pkg/ok/ok_test.go": `package ok

import "testing"

func TestValue(t *testing.T) {
	if Value() != 1 {
		t.Fatal("unexpected value")
	}
}
`,
		"pkg/fail/fail_test.go": `package fail

import "testing"

func TestFail(t *testing.T) {
	t.Fatal("intentional failure")
}
`,
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	return root
}

func TestDefaultGoTestRunner_PassAndFailBoundaries(t *testing.T) {
	t.Parallel()
	if got := PackageIDToGoTestPattern(""); got != "./" {
		t.Fatalf("empty pattern = %q, want ./", got)
	}
	if got := PackageIDToGoTestPattern("./pkg/ok"); got != "./pkg/ok" {
		t.Fatalf("prefixed pattern = %q", got)
	}

	root := createHermeticGoModule(t)
	if err := DefaultGoTestRunner(context.TODO(), root, []string{"pkg/ok"}, 30*time.Second, nil); err != nil {
		t.Fatalf("DefaultGoTestRunner passing pkg failed: %v", err)
	}

	var buf bytes.Buffer
	err := DefaultGoTestRunner(context.Background(), root, []string{"pkg/fail"}, 30*time.Second, &buf)
	if err == nil || !strings.Contains(err.Error(), "1 impacted package(s) failed") {
		t.Fatalf("expected failure error, got %v", err)
	}
	if !strings.Contains(buf.String(), "./pkg/fail") {
		t.Fatalf("expected failure output to mention ./pkg/fail, got %q", buf.String())
	}
}

func TestExecuteImpactedRun_BoundariesAndErrors(t *testing.T) {
	t.Parallel()
	root := createHermeticGoModule(t)
	cachePath := filepath.Join(root, ".cache", "receipts.json")

	dryRes, err := ExecuteImpactedRun(context.TODO(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  root,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			DryRun:       true,
			CachePath:    cachePath,
		},
	})
	if err != nil || dryRes.ReceiptsSaved || len(dryRes.Passed) != 0 {
		t.Fatalf("dry run unexpected result: res=%+v err=%v", dryRes, err)
	}

	failRunner := func(_ context.Context, _ string, _ []string, _ time.Duration, _ io.Writer) error {
		return errors.New("runner failed")
	}
	failRes, failErr := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  root,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			CachePath:    cachePath,
		},
		Runner: failRunner,
	})
	if failErr == nil || len(failRes.Failed) == 0 || failRes.ReceiptsSaved {
		t.Fatalf("expected failed run without receipts: res=%+v err=%v", failRes, failErr)
	}

	okRunner := func(_ context.Context, _ string, _ []string, _ time.Duration, _ io.Writer) error {
		return nil
	}
	passRes, passErr := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  root,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			CachePath:    cachePath,
		},
		Runner: okRunner,
	})
	if passErr != nil || !passRes.ReceiptsSaved || len(passRes.Passed) != 1 {
		t.Fatalf("expected pass with saved receipt: res=%+v err=%v", passRes, passErr)
	}

	// Second run hits receipt cache so len(plan.ToRun) == 0.
	cachedRes, cachedErr := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  root,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			CachePath:    cachePath,
		},
		Runner: failRunner,
	})
	if cachedErr != nil || len(cachedRes.Skipped) != 1 || len(cachedRes.Passed) != 0 {
		t.Fatalf("expected cached skip run: res=%+v err=%v", cachedRes, cachedErr)
	}

	// Unwritable cache path (parent is a regular file) fails on save.
	blockerFile := filepath.Join(root, "blocker")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	_, saveErr := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  root,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			Force:        true,
			CachePath:    filepath.Join(blockerFile, "nested", "receipts.json"),
		},
		Runner: okRunner,
	})
	if saveErr == nil || !strings.Contains(saveErr.Error(), "failed persisting pass receipts") {
		t.Fatalf("expected cache save error, got %v", saveErr)
	}
}

func TestPassReceiptCache_NilInvalidAndCorruptBoundaries(t *testing.T) {
	t.Parallel()
	var nilCache *PassReceiptCache
	if nilCache.HasPassingReceipt("pkg/a", "abc") {
		t.Fatal("nil cache must return false")
	}
	if err := nilCache.RecordPass("pkg/a", "abc", time.Time{}); err == nil {
		t.Fatal("nil cache RecordPass must fail")
	}
	if err := nilCache.Save(); err == nil {
		t.Fatal("nil cache Save must fail")
	}

	memCache := LoadPassReceiptCache("")
	if err := memCache.RecordPass("", "abc", time.Time{}); err == nil {
		t.Fatal("blank pkg must fail")
	}
	if err := memCache.RecordPass("pkg/a", "", time.Time{}); err == nil {
		t.Fatal("blank hash must fail")
	}
	if err := memCache.RecordPass("pkg/a", "h1", time.Time{}); err != nil {
		t.Fatalf("RecordPass zero time failed: %v", err)
	}
	if err := memCache.Save(); err != nil {
		t.Fatalf("in-memory Save must be no-op: %v", err)
	}
	if memCache.HasPassingReceipt("", "h1") || memCache.HasPassingReceipt("pkg/a", "") || memCache.HasPassingReceipt("pkg/missing", "h1") {
		t.Fatal("expected false for blank/missing receipt lookups")
	}

	dir := t.TempDir()
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := fileutil.WriteFile(corruptPath, []byte("{corrupt"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	corruptCache := LoadPassReceiptCache(corruptPath)
	if err := corruptCache.Save(); err != nil {
		t.Fatalf("clean Save must be no-op: %v", err)
	}
}

func TestHashPackageContentsAndSelectPackagesBoundaries(t *testing.T) {
	t.Parallel()
	if _, err := HashPackageContents(t.TempDir(), ""); err == nil {
		t.Fatal("expected error for blank package id")
	}
	if _, err := HashPackageContents(t.TempDir(), "."); err == nil {
		t.Fatal("expected error for dot package id")
	}

	root := t.TempDir()
	missingHash, err := HashPackageContents(root, "pkg/does-not-exist")
	if err != nil || missingHash == "" {
		t.Fatalf("missing pkg hash failed: hash=%q err=%v", missingHash, err)
	}

	pkgDir := filepath.Join(root, "pkg", "sample")
	for _, skipDir := range []string{".git", "vendor", "node_modules"} {
		if err := fileutil.MkdirAll(filepath.Join(pkgDir, skipDir), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir %s: %v", skipDir, err)
		}
		if err := fileutil.WriteFile(filepath.Join(pkgDir, skipDir, "ignored.txt"), []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write ignored: %v", err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(pkgDir, "a.go"), []byte("package sample\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write a.go: %v", err)
	}

	sel, err := SelectPackagesToRun(root, []string{"", ".", "pkg/sample", "pkg/sample", DefaultFailOpenPackage}, nil, false)
	if err != nil {
		t.Fatalf("SelectPackagesToRun failed: %v", err)
	}
	if len(sel.ToRun) != 2 {
		t.Fatalf("expected 2 unique packages to run, got %v", sel.ToRun)
	}
}

func TestImpactHelpersAndMarkdownFormatting(t *testing.T) {
	t.Parallel()
	if _, err := ListChangedFilesSinceDiff(t.TempDir(), "   "); err == nil {
		t.Fatal("expected blank diffRef error")
	}
	if _, err := PlanImpactedRun(context.TODO(), ImpactedRunOptions{ProjectRoot: t.TempDir()}); err == nil {
		t.Fatal("expected error when both DiffRef and ChangedFiles are empty")
	}
	if got := normalizePackageID("..."); got != DefaultFailOpenPackage {
		t.Fatalf("normalizePackageID(...) = %q", got)
	}
	if got := firstNonEmpty("  ", "", "fallback"); got != "fallback" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty(" ", ""); got != "" {
		t.Fatalf("firstNonEmpty blank = %q", got)
	}
	if !failOpenEnabled(ImpactOptions{}) {
		t.Fatal("default failOpenEnabled must be true")
	}
	f := false
	if failOpenEnabled(ImpactOptions{FailOpen: &f}) {
		t.Fatal("explicit false failOpenEnabled must be false")
	}
	if _, wd, err := ensureImpactContext(context.TODO(), ""); err != nil || wd == "" {
		t.Fatalf("ensureImpactContext failed: wd=%q err=%v", wd, err)
	}

	root := t.TempDir()
	outside := t.TempDir()
	normalized := normalizeChangedFiles(root, []string{
		"",
		filepath.Join(root, "pkg", "a", "a.go"),
		filepath.Join(outside, "escape.go"),
		"./pkg/a/a.go",
		".",
	})
	if len(normalized) != 1 || normalized[0] != "pkg/a/a.go" {
		t.Fatalf("unexpected normalized files: %v", normalized)
	}

	// BuildPackageDAG canceled context and symlink escape boundaries.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := BuildPackageDAG(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, ".hidden"), paths.DirPerm750); err != nil {
		t.Fatalf("mkdir hidden: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}
	if _, err := BuildPackageDAG(context.Background(), root); err != nil {
		t.Fatalf("BuildPackageDAG with symlink escape failed: %v", err)
	}

	emptyMD := FormatDiscoveredTargetsMarkdown(nil)
	if !strings.Contains(emptyMD, "No test targets discovered") {
		t.Fatalf("unexpected empty markdown: %q", emptyMD)
	}
	targets := []DiscoveredTarget{
		{Language: "python", Path: "b.py", Line: 10, Function: "test_b"},
		{Language: "go", Path: "a_test.go", Line: 20, Function: "TestZ"},
		{Language: "go", Path: "a_test.go", Line: 10, Function: "TestB", CriteriaRefs: []string{"CRIT-1"}},
		{Language: "go", Path: "a_test.go", Line: 10, Function: "TestA"},
		{Language: "go", Path: "b_test.go", Line: 5, Function: "TestC"},
	}
	md := FormatDiscoveredTargetsMarkdown(targets)
	if !strings.Contains(md, "CRIT-1") || strings.Index(md, "TestA") > strings.Index(md, "TestB") {
		t.Fatalf("unexpected sorted markdown:\n%s", md)
	}
}
