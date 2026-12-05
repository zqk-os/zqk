package search

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateIncludePatterns(t *testing.T) {
	if err := validateIncludePatterns([]string{"", "  ", "*_test.go", "docs/*.md", "pkg/**"}); err != nil {
		t.Fatalf("expected valid include patterns, got error: %v", err)
	}
	if err := validateIncludePatterns([]string{"[invalid"}); err == nil || !strings.Contains(err.Error(), "invalid include glob pattern") {
		t.Fatalf("expected malformed include glob error, got: %v", err)
	}
}

func TestMatchesIncludePattern(t *testing.T) {
	if !matchesIncludePattern("pkg/search/engine.go", nil) {
		t.Fatal("empty include patterns should include all files")
	}
	if !matchesIncludePattern("pkg/search/engine_test.go", []string{"*_test.go"}) {
		t.Fatal("expected basename glob *_test.go to match nested test file")
	}
	if matchesIncludePattern("pkg/search/engine.go", []string{"*_test.go"}) {
		t.Fatal("did not expect *_test.go to match non-test file")
	}
	if !matchesIncludePattern("docs/guide.md", []string{"docs/*.md"}) {
		t.Fatal("expected docs/*.md to match docs/guide.md")
	}
}

func TestSearch_IncludePatterns_AndExcludePrecedence(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"pkg/core/alpha.go":      "package core\nfunc AlphaNeedle() {}\n",
		"pkg/core/alpha_test.go": "package core\nfunc TestAlphaNeedle() {}\n",
		"docs/readme.md":         "# AlphaNeedle documentation\n",
		"scripts/helper.sh":      "echo AlphaNeedle\n",
	}
	for rel, content := range files {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}
		if err := fileutil.WriteFile(abs, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", rel, err)
		}
	}

	eng := NewEngine(root)

	// 1. Include only *_test.go (both linear and indexed)
	for _, useIdx := range []bool{false, true} {
		res, err := eng.Search(context.Background(), SearchOptions{
			Query:           "AlphaNeedle",
			IncludePatterns: []string{"*_test.go"},
			UseIndex:        useIdx,
		})
		if err != nil {
			t.Fatalf("Search(useIndex=%v) failed: %v", useIdx, err)
		}
		if len(res.Matches) != 1 || filepath.ToSlash(res.Matches[0].File) != "pkg/core/alpha_test.go" {
			t.Fatalf("useIndex=%v: expected only pkg/core/alpha_test.go, got %+v", useIdx, res.Matches)
		}
	}

	// 2. Include *.go AND exclude *_test.go -> exclude takes precedence
	res, err := eng.Search(context.Background(), SearchOptions{
		Query:           "AlphaNeedle",
		IncludePatterns: []string{"*.go"},
		ExcludePatterns: []string{"*_test.go"},
	})
	if err != nil {
		t.Fatalf("Search(include+exclude) failed: %v", err)
	}
	if len(res.Matches) != 1 || filepath.ToSlash(res.Matches[0].File) != "pkg/core/alpha.go" {
		t.Fatalf("expected only pkg/core/alpha.go, got %+v", res.Matches)
	}

	// 3. Multiple include patterns (docs/*.md and *.sh)
	res, err = eng.Search(context.Background(), SearchOptions{
		Query:            "AlphaNeedle",
		IncludePatterns:  []string{"docs/*.md", "*.sh"},
		FilesWithMatches: true,
	})
	if err != nil {
		t.Fatalf("Search(multi-include) failed: %v", err)
	}
	proj := ToFilesWithMatchesResult(res)
	if len(proj.Files) != 2 {
		t.Fatalf("expected 2 files matching docs/*.md or *.sh, got %+v", proj.Files)
	}

	// 4. Malformed include glob fails closed
	_, err = eng.Search(context.Background(), SearchOptions{
		Query:           "AlphaNeedle",
		IncludePatterns: []string{"[invalid"},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid include glob pattern") {
		t.Fatalf("expected malformed include glob error, got: %v", err)
	}
}
