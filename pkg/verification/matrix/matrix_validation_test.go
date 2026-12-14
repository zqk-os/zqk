package matrix

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_RejectsUnknownDimensionAndStatus(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcFile := filepath.Join(root, "src", "app.go")
	if err := fileutil.MkdirAll(filepath.Dir(srcFile), fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(srcFile, []byte("package main\nfunc main() {}\n"), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	engine, err := NewEngine(root, filepath.Join(root, ".matrix", "verification_matrix.json"), nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	t.Run("stamp rejects unknown dimension", func(t *testing.T) {
		_, err := engine.StampFileCheck(context.Background(), StampRequest{
			Path:      "src/app.go",
			Dimension: DimensionCode("BOGUS"),
			Status:    CheckStatusPassed,
			Evaluator: "tester",
		})
		if err == nil {
			t.Fatal("expected error for unknown dimension, got nil")
		}
		for _, want := range []string{"BOGUS", "HCODE", "EFFPERF", "ERRHYG", "CONCURR", "SECOBS", "DOCSIG"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected error to contain %q, got %q", want, err.Error())
			}
		}
	})

	t.Run("stamp rejects unknown status", func(t *testing.T) {
		_, err := engine.StampFileCheck(context.Background(), StampRequest{
			Path:      "src/app.go",
			Dimension: DimensionHCODE,
			Status:    CheckStatus("bogus"),
			Evaluator: "tester",
		})
		if err == nil {
			t.Fatal("expected error for unknown status, got nil")
		}
		for _, want := range []string{"bogus", "passed", "failed", "pending"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected error to contain %q, got %q", want, err.Error())
			}
		}
	})

	t.Run("evaluate scorecard rejects unknown dimension", func(t *testing.T) {
		sc := &FileScorecard{
			FilePath:  "src/app.go",
			Dimension: DimensionCode("BOGUS"),
		}
		_, err := engine.EvaluateScorecard(context.Background(), sc, false)
		if err == nil {
			t.Fatal("expected error for unknown scorecard dimension, got nil")
		}
		for _, want := range []string{"BOGUS", "HCODE", "DOCSIG"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("expected error to contain %q, got %q", want, err.Error())
			}
		}
	})
}

func TestEngine_RejectsPathsOutsideProjectRoot(t *testing.T) {
	t.Parallel()

	parent := t.TempDir()
	root := filepath.Join(parent, "proj")
	if err := fileutil.MkdirAll(filepath.Join(root, "src"), fileutil.StandardDirPerm); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}

	outsideFile := filepath.Join(parent, "outside.txt")
	if err := fileutil.WriteFile(outsideFile, []byte("secret-outside-content\n"), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("write outside file failed: %v", err)
	}

	symlinkPath := filepath.Join(root, "src", "escape.go")
	if err := fileutil.Symlink(outsideFile, symlinkPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}

	engine, err := NewEngine(root, filepath.Join(root, ".matrix", "verification_matrix.json"), nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	pathsToReject := []struct {
		name string
		path string
	}{
		{"relative_traversal", "../outside.txt"},
		{"nested_traversal", "src/../../outside.txt"},
		{"absolute_outside", outsideFile},
		{"symlink_escape", "src/escape.go"},
	}

	for _, tc := range pathsToReject {
		t.Run("EvaluateFile_"+tc.name, func(t *testing.T) {
			_, _, err := engine.EvaluateFile(context.Background(), tc.path, true)
			if err == nil {
				t.Fatalf("expected EvaluateFile(%q) to fail, got nil", tc.path)
			}
			if !strings.Contains(err.Error(), "outside project root") {
				t.Errorf("expected outside project root error for %q, got %q", tc.path, err.Error())
			}
		})

		t.Run("StampFileCheck_"+tc.name, func(t *testing.T) {
			_, err := engine.StampFileCheck(context.Background(), StampRequest{
				Path:      tc.path,
				Dimension: DimensionHCODE,
				Status:    CheckStatusPassed,
				Evaluator: "tester",
			})
			if err == nil {
				t.Fatalf("expected StampFileCheck(%q) to fail, got nil", tc.path)
			}
			if !strings.Contains(err.Error(), "outside project root") {
				t.Errorf("expected outside project root error for %q, got %q", tc.path, err.Error())
			}
		})
	}
}
