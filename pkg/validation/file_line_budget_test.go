package validation

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const maxDecomposedPkgFileLines = 1500

// checkFileLineBudget counts lines in path and returns an error if the file
// cannot be read or exceeds maxLines.
func checkFileLineBudget(path string, maxLines int) (int, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	lineCount := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lineCount++
	}
	if lineCount > maxLines {
		return lineCount, fmt.Errorf("%s has %d lines, exceeding %d-line budget", path, lineCount, maxLines)
	}
	return lineCount, nil
}

func TestDecomposedPkgFileLineBudget(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	targets := []string{
		"pkg/validation/go_validator.go",
		"pkg/validation/go_validator_constraints.go",
		"pkg/scheduler/lifecycle_coordination.go",
		"pkg/scheduler/lifecycle_watchers.go",
		"pkg/traversal/parser.go",
		"pkg/traversal/lexer.go",
	}

	t.Run("target_files_within_1500_line_budget", func(t *testing.T) {
		for _, relPath := range targets {
			fullPath := filepath.Join(repoRoot, filepath.FromSlash(relPath))
			lines, err := checkFileLineBudget(fullPath, maxDecomposedPkgFileLines)
			if err != nil {
				t.Fatalf("line budget check failed for %s: %v", relPath, err)
			}
			if lines == 0 {
				t.Fatalf("expected non-empty file for %s", relPath)
			}
		}
	})

	t.Run("negative_boundary_rejects_oversized_fixture", func(t *testing.T) {
		tmpDir := t.TempDir()

		exactPath := filepath.Join(tmpDir, "exact_1500.go")
		exactContent := strings.Repeat("// line\n", maxDecomposedPkgFileLines)
		if err := fileutil.WriteFile(exactPath, []byte(exactContent), 0o600); err != nil {
			t.Fatalf("write exact fixture: %v", err)
		}
		lines, err := checkFileLineBudget(exactPath, maxDecomposedPkgFileLines)
		if err != nil {
			t.Fatalf("expected exact %d-line fixture to pass, got error: %v", maxDecomposedPkgFileLines, err)
		}
		if lines != maxDecomposedPkgFileLines {
			t.Fatalf("expected %d lines, got %d", maxDecomposedPkgFileLines, lines)
		}

		oversizedPath := filepath.Join(tmpDir, "oversized_1501.go")
		oversizedContent := strings.Repeat("// line\n", maxDecomposedPkgFileLines+1)
		if err := fileutil.WriteFile(oversizedPath, []byte(oversizedContent), 0o600); err != nil {
			t.Fatalf("write oversized fixture: %v", err)
		}
		lines, err = checkFileLineBudget(oversizedPath, maxDecomposedPkgFileLines)
		if err == nil {
			t.Fatalf("expected oversized %d-line fixture to fail budget check, but got nil error", lines)
		}
		if lines != maxDecomposedPkgFileLines+1 {
			t.Fatalf("expected %d lines reported for oversized fixture, got %d", maxDecomposedPkgFileLines+1, lines)
		}
		if !strings.Contains(err.Error(), "exceeding 1500-line budget") {
			t.Fatalf("expected budget violation message, got: %v", err)
		}
	})

	t.Run("negative_boundary_rejects_missing_file", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "does_not_exist.go")
		if _, err := checkFileLineBudget(missingPath, maxDecomposedPkgFileLines); err == nil {
			t.Fatalf("expected missing file to fail closed")
		}
	})
}
