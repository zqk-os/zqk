package scanner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestYAMLScanner_EdgeBranches(t *testing.T) {
	// Non-existent root -> IsNotExist ignored, empty slice returned.
	sMissing := NewYAMLScanner(filepath.Join(t.TempDir(), "does-not-exist"))
	files, err := sMissing.Scan()
	if err != nil || len(files) != 0 {
		t.Fatalf("Scan(missing) = (%d, %v), want (0, nil)", len(files), err)
	}

	root := t.TempDir()
	unmappedDir := filepath.Join(root, "custom_items")
	if err := fileutil.MkdirAll(unmappedDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir unmappedDir: %v", err)
	}

	// AppleDouble file + non-YAML file should be skipped.
	if err := fileutil.WriteFile(filepath.Join(unmappedDir, "._ghost.yaml"), []byte("id: GHOST\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(unmappedDir, "notes.txt"), []byte("hello"), paths.FilePerm644); err != nil {
		t.Fatalf("write notes: %v", err)
	}

	// 64-char hex CAS filename WITHOUT id field (covers extractIDAndKindFromFile empty return).
	hexNoID := strings.Repeat("a", 64) + ".yaml"
	if err := fileutil.WriteFile(filepath.Join(unmappedDir, hexNoID), []byte("title: no id here\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write hexNoID: %v", err)
	}

	// 64-char hex CAS filename WITH id and kind fields.
	hexWithID := strings.Repeat("b", 64) + ".yaml"
	if err := fileutil.WriteFile(filepath.Join(unmappedDir, hexWithID), []byte("id: CUST-1\nkind: goal\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write hexWithID: %v", err)
	}

	s := NewYAMLScanner(root)
	// Add an invalid glob pattern to exercise filepath.Match error fallback in shouldExclude.
	s.excludePatterns = append(s.excludePatterns, "[invalid-glob", "*.skip.yaml")
	if err := fileutil.WriteFile(filepath.Join(unmappedDir, "ignored.skip.yaml"), []byte("id: IGN\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write ignored: %v", err)
	}
	if !s.shouldExclude(filepath.Join("vendor", "a.yaml")) && len(s.excludeDirs) > 0 {
		if !s.shouldExclude(filepath.Join(s.excludeDirs[0], "a.yaml")) {
			t.Fatalf("expected excludeDir %q to be excluded", s.excludeDirs[0])
		}
	}

	found, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(found) == 0 {
		t.Fatal("expected at least one YAML file found")
	}

	if id, kind := s.extractIDAndKindFromFile(filepath.Join(unmappedDir, hexNoID)); id != "" || kind != "" {
		t.Fatalf("extractIDAndKindFromFile(no id) = (%q, %q), want empty", id, kind)
	}
}
