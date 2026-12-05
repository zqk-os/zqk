package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateExcludePatterns(t *testing.T) {
	t.Parallel()

	valid := []string{"", "   ", "*_test.go", "docs/*.md", "pkg/foo/*", "testdata", "./docs/**"}
	if err := validateExcludePatterns(valid); err != nil {
		t.Fatalf("expected valid patterns to pass validation, got: %v", err)
	}

	malformed := [][]string{
		{"[invalid"},
		{"*_test.go", "docs/[unclosed/*.go"},
	}
	for _, tc := range malformed {
		err := validateExcludePatterns(tc)
		if err == nil {
			t.Fatalf("expected malformed patterns %v to fail validation", tc)
		}
		if !errors.Is(err, filepath.ErrBadPattern) {
			t.Errorf("expected error wrapping filepath.ErrBadPattern for %v, got: %v", tc, err)
		}
	}
}

func TestMatchesExcludePattern(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		relPath  string
		patterns []string
		want     bool
	}{
		{
			name:     "basename glob at root",
			relPath:  "engine_test.go",
			patterns: []string{"*_test.go"},
			want:     true,
		},
		{
			name:     "basename glob nested",
			relPath:  "pkg/search/engine_test.go",
			patterns: []string{"*_test.go"},
			want:     true,
		},
		{
			name:     "basename glob non-match",
			relPath:  "pkg/search/engine.go",
			patterns: []string{"*_test.go"},
			want:     false,
		},
		{
			name:     "relative path glob matches direct child",
			relPath:  "docs/guide.md",
			patterns: []string{"docs/*.md"},
			want:     true,
		},
		{
			name:     "relative path glob does not match different extension",
			relPath:  "docs/code.go",
			patterns: []string{"docs/*.md"},
			want:     false,
		},
		{
			name:     "relative path glob does not skip parent dir itself",
			relPath:  "docs",
			patterns: []string{"docs/*.md"},
			want:     false,
		},
		{
			name:     "subtree wildcard matches direct child",
			relPath:  "docs/guide.md",
			patterns: []string{"docs/*"},
			want:     true,
		},
		{
			name:     "subtree wildcard matches deeply nested child",
			relPath:  "docs/sub/deep/guide.md",
			patterns: []string{"docs/*"},
			want:     true,
		},
		{
			name:     "subtree wildcard matches directory for early skip",
			relPath:  "docs",
			patterns: []string{"docs/*"},
			want:     true,
		},
		{
			name:     "subtree wildcard does not match sibling prefix",
			relPath:  "docs2/guide.md",
			patterns: []string{"docs/*"},
			want:     false,
		},
		{
			name:     "segment match excludes nested testdata file",
			relPath:  "pkg/foo/testdata/bar.go",
			patterns: []string{"testdata"},
			want:     true,
		},
		{
			name:     "segment match does not match partial segment name",
			relPath:  "pkg/foo/testdata_extra/bar.go",
			patterns: []string{"testdata"},
			want:     false,
		},
		{
			name:     "directory prefix pattern matches nested file",
			relPath:  "pkg/foo/testdata/bar.go",
			patterns: []string{"pkg/foo/testdata"},
			want:     true,
		},
		{
			name:     "leading dot-slash and trailing slash normalized",
			relPath:  "./pkg/foo/bar.go",
			patterns: []string{"./pkg/foo/"},
			want:     true,
		},
		{
			name:     "empty patterns never exclude",
			relPath:  "pkg/search/engine.go",
			patterns: []string{"", "  "},
			want:     false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := matchesExcludePattern(tc.relPath, tc.patterns)
			if got != tc.want {
				t.Errorf("matchesExcludePattern(%q, %v) = %v, want %v", tc.relPath, tc.patterns, got, tc.want)
			}
		})
	}
}

func setupExcludeTestWorkspace(t *testing.T, extraFiles int) string {
	t.Helper()
	ws := t.TempDir()

	files := map[string]string{
		"pkg/core/engine.go": `package core

// Engine orchestrates work.
type Engine struct{}

func NewEngine() *Engine { return &Engine{} }

func (e *Engine) Run() {}
`,
		"pkg/core/engine_test.go": `package core

import "testing"

func TestEngineRun(t *testing.T) {
	e := NewEngine()
	e.Run()
}
`,
		"pkg/core/testdata/fixture.go": `package testdata

type Engine struct{}

func FixtureEngine() {
	_ = Engine{}
}
`,
		"docs/guide.md": "# Engine Guide\nUse Engine for orchestration.\n",
		"docs/notes.go": "package docs\n// Engine helper in docs.\nfunc DocsEngine() {}\n",
	}

	for i := 0; i < extraFiles; i++ {
		rel := fmt.Sprintf("pkg/filler/file_%02d.go", i)
		files[rel] = fmt.Sprintf("package filler\n\nfunc Helper%02d() int { return %d }\n", i, i)
	}

	for rel, content := range files {
		abs := filepath.Join(ws, filepath.FromSlash(rel))
		if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
			t.Fatalf("EnsureDir failed for %s: %v", rel, err)
		}
		if err := fileutil.WriteFile(abs, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile failed for %s: %v", rel, err)
		}
	}
	return ws
}

func TestSearch_ExcludePatterns_TextIndexedAndLinear(t *testing.T) {
	t.Parallel()

	// Create >50 files so the trigram index path is activated.
	ws := setupExcludeTestWorkspace(t, 55)
	engine := NewEngine(ws)

	// Warm the persistent trigram index without exclusions first.
	if err := engine.BuildTrigramIndex(SearchOptions{}); err != nil {
		t.Fatalf("BuildTrigramIndex failed: %v", err)
	}

	for _, useIndex := range []bool{true, false} {
		name := "linear"
		if useIndex {
			name = "indexed"
		}
		t.Run(name, func(t *testing.T) {
			res, err := engine.Search(context.Background(), SearchOptions{
				Query:           "Engine",
				UseIndex:        useIndex,
				ExcludePatterns: []string{"*_test.go", "testdata", "docs/*"},
			})
			if err != nil {
				t.Fatalf("Search (%s) failed: %v", name, err)
			}
			if len(res.Matches) == 0 {
				t.Fatalf("expected matches in pkg/core/engine.go, got 0")
			}
			for _, m := range res.Matches {
				got := filepath.ToSlash(m.File)
				if got != "pkg/core/engine.go" {
					t.Errorf("unexpected match in excluded file %q", got)
				}
			}
		})
	}

	// Ensure the shared trigram index cache did NOT prune excluded files.
	resAll, err := engine.Search(context.Background(), SearchOptions{
		Query:            "Engine",
		UseIndex:         true,
		FilesWithMatches: true,
	})
	if err != nil {
		t.Fatalf("unfiltered Search failed: %v", err)
	}
	foundTest := false
	for _, f := range resAll.Files {
		if filepath.ToSlash(f) == "pkg/core/engine_test.go" {
			foundTest = true
			break
		}
	}
	if !foundTest {
		t.Errorf("expected pkg/core/engine_test.go to remain searchable after excluded query; got %v", resAll.Files)
	}
}

func TestSearch_ExcludePatterns_RelativeGlobPreservesSibling(t *testing.T) {
	t.Parallel()

	ws := setupExcludeTestWorkspace(t, 0)
	engine := NewEngine(ws)

	res, err := engine.Search(context.Background(), SearchOptions{
		Query:            "Engine",
		FilesWithMatches: true,
		ExcludePatterns:  []string{"docs/*.md", "*_test.go", "testdata"},
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}

	got := make(map[string]bool, len(res.Files))
	for _, f := range res.Files {
		got[filepath.ToSlash(f)] = true
	}
	if !got["pkg/core/engine.go"] || !got["docs/notes.go"] {
		t.Errorf("expected pkg/core/engine.go and docs/notes.go, got %v", res.Files)
	}
	if got["docs/guide.md"] || got["pkg/core/engine_test.go"] || got["pkg/core/testdata/fixture.go"] {
		t.Errorf("excluded files leaked into results: %v", res.Files)
	}
}

func TestSearch_ExcludePatterns_ASTAndRefsAndCount(t *testing.T) {
	t.Parallel()

	ws := setupExcludeTestWorkspace(t, 0)
	engine := NewEngine(ws)

	t.Run("ast mode", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Mode:            ModeAST,
			Query:           "Engine",
			ExcludePatterns: []string{"*_test.go", "testdata", "docs/*"},
		})
		if err != nil {
			t.Fatalf("AST Search failed: %v", err)
		}
		if len(res.Matches) == 0 {
			t.Fatalf("expected AST matches in pkg/core/engine.go, got 0")
		}
		for _, m := range res.Matches {
			if filepath.ToSlash(m.File) != "pkg/core/engine.go" {
				t.Errorf("unexpected AST match in excluded file %q", m.File)
			}
		}
	})

	t.Run("refs mode", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Mode:            ModeRefs,
			RefsSymbol:      "Engine",
			ExcludePatterns: []string{"*_test.go", "testdata", "docs/*"},
		})
		if err != nil {
			t.Fatalf("Refs Search failed: %v", err)
		}
		if len(res.Matches) == 0 {
			t.Fatalf("expected Refs matches in pkg/core/engine.go, got 0")
		}
		for _, m := range res.Matches {
			if filepath.ToSlash(m.File) != "pkg/core/engine.go" {
				t.Errorf("unexpected Refs match in excluded file %q", m.File)
			}
		}
	})

	t.Run("count mode", func(t *testing.T) {
		res, err := engine.Search(context.Background(), SearchOptions{
			Query:           "Engine",
			Count:           true,
			ExcludePatterns: []string{"*_test.go", "testdata", "docs/*"},
		})
		if err != nil {
			t.Fatalf("Count Search failed: %v", err)
		}
		if len(res.FileCounts) != 1 || filepath.ToSlash(res.FileCounts[0].File) != "pkg/core/engine.go" {
			t.Errorf("expected count only for pkg/core/engine.go, got %+v", res.FileCounts)
		}
	})
}

func TestSearch_ExcludePatterns_MalformedGlobFailsClosed(t *testing.T) {
	t.Parallel()

	ws := setupExcludeTestWorkspace(t, 0)
	engine := NewEngine(ws)

	_, err := engine.Search(context.Background(), SearchOptions{
		Query:           "Engine",
		ExcludePatterns: []string{"[invalid"},
	})
	if err == nil {
		t.Fatal("expected malformed exclude pattern to fail closed")
	}
	if !errors.Is(err, filepath.ErrBadPattern) {
		t.Errorf("expected filepath.ErrBadPattern, got: %v", err)
	}

	_, err = CollectFiles(ws, SearchOptions{
		ExcludePatterns: []string{"[invalid"},
	})
	if err == nil {
		t.Fatal("expected CollectFiles to fail closed on malformed exclude pattern")
	}
	if !errors.Is(err, filepath.ErrBadPattern) {
		t.Errorf("expected filepath.ErrBadPattern from CollectFiles, got: %v", err)
	}
}
