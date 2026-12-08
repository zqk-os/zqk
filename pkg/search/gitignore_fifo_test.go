package search

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSearchExcludesGitignoredAndHiddenDotfilesByDefault(t *testing.T) {
	root := t.TempDir()

	writeTestFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := fileutil.EnsureDir(filepath.Dir(full)); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := fileutil.WriteFile(full, []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	writeTestFile(".gitignore", "# secrets\n.env\nsecrets/\n*.secret\n!keep.secret\n")
	writeTestFile(".env", "K=needle_env\n")
	writeTestFile(".hidden_file", "needle_hidden\n")
	writeTestFile("secrets/k.txt", "needle_secret_dir\n")
	writeTestFile("api.secret", "needle_secret_ext\n")
	writeTestFile("keep.secret", "needle_negated\n")
	writeTestFile("src/main.go", "package main\n// needle_visible\n")

	eng := NewEngine(root)
	ctx := context.Background()

	// Default search must exclude .env, .hidden_file, secrets/k.txt, and api.secret,
	// while still finding src/main.go and negated keep.secret.
	res, err := eng.Search(ctx, SearchOptions{Query: "needle_", Path: root})
	if err != nil {
		t.Fatalf("default Search failed: %v", err)
	}
	found := make(map[string]bool, len(res.Matches))
	for _, m := range res.Matches {
		found[filepath.ToSlash(m.File)] = true
	}
	for _, forbidden := range []string{".env", ".hidden_file", "secrets/k.txt", "api.secret"} {
		if found[forbidden] {
			t.Fatalf("default search leaked ignored/hidden file %q (matches=%v)", forbidden, found)
		}
	}
	if !found["src/main.go"] {
		t.Fatalf("expected src/main.go in default search, got %v", found)
	}
	if !found["keep.secret"] {
		t.Fatalf("expected negated keep.secret in default search, got %v", found)
	}

	// With NoIgnore=true, secrets/k.txt and api.secret appear, but hidden dotfiles still require IncludeHidden.
	resNoIgnore, err := eng.Search(ctx, SearchOptions{Query: "needle_", Path: root, NoIgnore: true})
	if err != nil {
		t.Fatalf("NoIgnore Search failed: %v", err)
	}
	foundNoIgnore := make(map[string]bool, len(resNoIgnore.Matches))
	for _, m := range resNoIgnore.Matches {
		foundNoIgnore[filepath.ToSlash(m.File)] = true
	}
	if !foundNoIgnore["secrets/k.txt"] || !foundNoIgnore["api.secret"] {
		t.Fatalf("expected secrets/k.txt and api.secret with NoIgnore=true, got %v", foundNoIgnore)
	}
	if foundNoIgnore[".env"] || foundNoIgnore[".hidden_file"] {
		t.Fatalf("expected dotfiles still excluded when IncludeHidden=false, got %v", foundNoIgnore)
	}

	// With both NoIgnore=true and IncludeHidden=true, .env and .hidden_file are included.
	resAll, err := eng.Search(ctx, SearchOptions{Query: "needle_", Path: root, NoIgnore: true, IncludeHidden: true})
	if err != nil {
		t.Fatalf("NoIgnore+IncludeHidden Search failed: %v", err)
	}
	foundAll := make(map[string]bool, len(resAll.Matches))
	for _, m := range resAll.Matches {
		foundAll[filepath.ToSlash(m.File)] = true
	}
	for _, expected := range []string{".env", ".hidden_file", "secrets/k.txt", "api.secret", "src/main.go"} {
		if !foundAll[expected] {
			t.Fatalf("expected %q with NoIgnore+IncludeHidden, got %v", expected, foundAll)
		}
	}
}

func TestGitIgnoreNestedAndDoublestarRules(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := fileutil.EnsureDir(filepath.Dir(full)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(full, []byte(body), paths.FilePerm644); err != nil {
			t.Fatal(err)
		}
	}

	write(".gitignore", "**/generated/*.go\n/root_only.txt\n")
	write("pkg/sub/.gitignore", "local_only.txt\n")
	write("pkg/generated/gen.go", "package gen // needle\n")
	write("root_only.txt", "needle\n")
	write("pkg/root_only.txt", "needle\n")
	write("pkg/sub/local_only.txt", "needle\n")
	write("pkg/sub/keep.txt", "needle\n")

	files, err := CollectFiles(root, SearchOptions{})
	if err != nil {
		t.Fatalf("CollectFiles failed: %v", err)
	}
	relSet := make(map[string]bool, len(files))
	for _, f := range files {
		rel, _ := filepath.Rel(root, f)
		relSet[filepath.ToSlash(rel)] = true
	}
	for _, ignored := range []string{"pkg/generated/gen.go", "root_only.txt", "pkg/sub/local_only.txt"} {
		if relSet[ignored] {
			t.Fatalf("expected %q to be gitignored, got %v", ignored, relSet)
		}
	}
	for _, kept := range []string{"pkg/root_only.txt", "pkg/sub/keep.txt"} {
		if !relSet[kept] {
			t.Fatalf("expected %q to be collected, got %v", kept, relSet)
		}
	}
}
