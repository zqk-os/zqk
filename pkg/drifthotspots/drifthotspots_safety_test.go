package drifthotspots

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/kindnames"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAnalyze_ExtraKindSetDoesNotMutateCachedKindMapOrRace(t *testing.T) {
	tmp := t.TempDir()
	specsDir := filepath.Join(tmp, "specs")
	srcDir := filepath.Join(tmp, "src")
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specs: %v", err)
	}
	if err := fileutil.MkdirAll(srcDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "goal.yaml"), []byte("ontology: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	goSrc := "package sample\n\nfunc check(k string) bool { return k == \"ephemeral_extra_kind\" }\n"
	if err := fileutil.WriteFile(filepath.Join(srcDir, "sample.go"), []byte(goSrc), paths.FilePerm600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	// Run concurrent Analyze calls with distinct ExtraKindSet entries to verify -race safety.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("drifthotspots_test", "concurrent_analyze").StartSimple(func() {
			defer wg.Done()
			extra := map[string]struct{}{"ephemeral_extra_kind": {}}
			if idx%2 == 1 {
				extra = map[string]struct{}{"other_ephemeral_kind": {}}
			}
			_, err := Analyze(Options{
				RootDir:      srcDir,
				SpecsDir:     specsDir,
				ExtraKindSet: extra,
			})
			if err != nil {
				errCh <- err
			}
		})
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Analyze failed: %v", err)
	}

	// Verify the cached kindnames map was not polluted by ExtraKindSet.
	cached, err := kindnames.LoadKindNamesFromSpecsDir(specsDir)
	if err != nil {
		t.Fatalf("LoadKindNamesFromSpecsDir: %v", err)
	}
	if _, leaked := cached["ephemeral_extra_kind"]; leaked {
		t.Fatalf("ExtraKindSet polluted cached kindnames map")
	}

	// Verify a subsequent Analyze without ExtraKindSet does not flag ephemeral_extra_kind.
	findings, err := Analyze(Options{
		RootDir:  srcDir,
		SpecsDir: specsDir,
	})
	if err != nil {
		t.Fatalf("Analyze without ExtraKindSet: %v", err)
	}
	for _, f := range findings {
		if f.Literal == "ephemeral_extra_kind" {
			t.Fatalf("unexpected finding from polluted cache: %+v", f)
		}
	}
}

func TestAnalyze_WhitespaceRootDirFailsClosed(t *testing.T) {
	if _, err := Analyze(Options{RootDir: "   "}); err == nil {
		t.Fatalf("expected error for whitespace-only RootDir")
	}
}

func TestShouldScanFieldKeyLiteralPath_RejectsTraversalAndAbs(t *testing.T) {
	rejected := []string{
		"",
		"   ",
		"/pkg/foo.go",
		"pkg/../../outside.go",
		"cmd/a/../../../escape.go",
		"internal/../outside.go",
	}
	for _, p := range rejected {
		if ShouldScanFieldKeyLiteralPath(p) {
			t.Errorf("ShouldScanFieldKeyLiteralPath(%q) = true, want false", p)
		}
	}
	if !ShouldScanFieldKeyLiteralPath("pkg/example/file.go") {
		t.Errorf("ShouldScanFieldKeyLiteralPath(pkg/example/file.go) = false, want true")
	}
}

func TestWalkAndFixFieldKeyLiterals_BlocksTraversalOutsideRepoRoot(t *testing.T) {
	outer := t.TempDir()
	repoRoot := filepath.Join(outer, "repo")
	if err := fileutil.MkdirAll(filepath.Join(repoRoot, "pkg", "objects"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	fkSrc := "package objects\nconst (\n\tFieldKeyTitle = \"title\"\n)\n"
	if err := fileutil.WriteFile(filepath.Join(repoRoot, "pkg", "objects", "field_keys.go"), []byte(fkSrc), paths.FilePerm600); err != nil {
		t.Fatalf("write field_keys.go: %v", err)
	}
	outsideFile := filepath.Join(outer, "outside.go")
	origOutside := "package outside\nvar m = map[string]any{\"title\": 1}\n"
	if err := fileutil.WriteFile(outsideFile, []byte(origOutside), paths.FilePerm600); err != nil {
		t.Fatalf("write outside.go: %v", err)
	}

	res, err := WalkAndFixFieldKeyLiterals(WalkFieldKeyFixConfig{
		RepoRoot:  repoRoot,
		Write:     true,
		FilePaths: []string{"pkg/../../outside.go"},
	})
	if err != nil {
		t.Fatalf("WalkAndFixFieldKeyLiterals returned unexpected error: %v", err)
	}
	if res.FilesScanned != 0 || res.FilesChanged != 0 {
		t.Fatalf("expected traversal path to be skipped, got scanned=%d changed=%d", res.FilesScanned, res.FilesChanged)
	}
	gotOutside, err := fileutil.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("read outside.go: %v", err)
	}
	if strings.TrimSpace(string(gotOutside)) != strings.TrimSpace(origOutside) {
		t.Fatalf("outside.go was modified across repo boundary:\ngot:\n%s\nwant:\n%s", string(gotOutside), origOutside)
	}
}
