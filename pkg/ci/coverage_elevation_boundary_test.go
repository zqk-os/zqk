package ci

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateTargetSecurity_BoundaryFaults(t *testing.T) {
	t.Parallel()

	t.Run("rejects flag-like unsafe path", func(t *testing.T) {
		root := t.TempDir()
		_, err := ValidateTargetSecurity(root, "-unsafe-workflow.yml")
		if err == nil || !strings.Contains(err.Error(), "unsafe target path") {
			t.Fatalf("expected unsafe target path error, got %v", err)
		}
	})

	t.Run("rejects dangling symlink target", func(t *testing.T) {
		root := t.TempDir()
		brokenLink := filepath.Join(root, "broken-workflow.yml")
		missingTarget := filepath.Join(root, "missing-target.yml")
		if err := fileutil.Symlink(missingTarget, brokenLink); err != nil {
			t.Fatalf("create dangling symlink: %v", err)
		}

		_, err := ValidateTargetSecurity(root, "broken-workflow.yml")
		if err == nil || !strings.Contains(err.Error(), "failed to evaluate symlink") {
			t.Fatalf("expected symlink evaluation error, got %v", err)
		}
	})

	t.Run("rejects non-directory ancestor lstat error", func(t *testing.T) {
		root := t.TempDir()
		blocker := filepath.Join(root, "regular-file")
		if err := fileutil.WriteFile(blocker, []byte("not-a-dir"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}

		_, err := ValidateTargetSecurity(root, filepath.Join("regular-file", "child.yml"))
		if err == nil || !strings.Contains(err.Error(), "error reading path") {
			t.Fatalf("expected error reading path under regular file, got %v", err)
		}
	})
}

func TestInitCI_ErrorBoundaries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("rejects blank repo root", func(t *testing.T) {
		_, err := InitCI(ctx, InitOptions{RepoRoot: "   "})
		if err == nil || !strings.Contains(err.Error(), "repository root") {
			t.Fatalf("expected blank repo root error, got %v", err)
		}
	})

	t.Run("rejects formula path escaping root", func(t *testing.T) {
		root := t.TempDir()
		_, err := InitCI(ctx, InitOptions{
			RepoRoot:    root,
			FormulaPath: "../../../escaped-formula.rb",
		})
		if err == nil || !strings.Contains(err.Error(), "escapes repository root") {
			t.Fatalf("expected formula path traversal error, got %v", err)
		}
	})

	t.Run("fails when formula exists without force", func(t *testing.T) {
		root := t.TempDir()
		formulaPath := filepath.Join(root, DefaultFormulaRelPath)
		if err := fileutil.MkdirAll(filepath.Dir(formulaPath), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir formula dir: %v", err)
		}
		if err := fileutil.WriteFile(formulaPath, []byte("existing"), paths.FilePerm644); err != nil {
			t.Fatalf("write existing formula: %v", err)
		}

		_, err := InitCI(ctx, InitOptions{
			RepoRoot: root,
			Force:    false,
		})
		if err == nil || !strings.Contains(err.Error(), "target file already exists") {
			t.Fatalf("expected formula already exists error, got %v", err)
		}
	})
}

func TestWriteScaffoldFile_IOFailureBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("mkdir fails when parent is regular file", func(t *testing.T) {
		root := t.TempDir()
		blocker := filepath.Join(root, "blocker")
		if err := fileutil.WriteFile(blocker, []byte("file"), paths.FilePerm644); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		err := writeScaffoldFile(filepath.Join(blocker, "nested", "zqk.yml"), []byte("data"), true)
		if err == nil || !strings.Contains(err.Error(), "failed to create directory") {
			t.Fatalf("expected mkdir failure, got %v", err)
		}
	})

	t.Run("write fails when target path is existing directory", func(t *testing.T) {
		root := t.TempDir()
		targetDir := filepath.Join(root, "dir-as-file")
		if err := fileutil.MkdirAll(targetDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir targetDir: %v", err)
		}

		err := writeScaffoldFile(targetDir, []byte("data"), true)
		if err == nil || !strings.Contains(err.Error(), "failed to write") {
			t.Fatalf("expected write failure on directory collision, got %v", err)
		}
	})
}

func TestDispatchSwarmRunner_DefaultParallelismFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, maxParallel := range []int{0, -2} {
		res, err := DispatchSwarmRunner(ctx, SwarmRunnerOptions{
			RepoRoot:    t.TempDir(),
			TokenBudget: 30000,
			MaxParallel: maxParallel,
			Entrypoint:  "ci-boundary",
			DryRun:      true,
		})
		if err != nil {
			t.Fatalf("DispatchSwarmRunner(maxParallel=%d) unexpected error: %v", maxParallel, err)
		}
		if res.MaxParallel != DefaultMaxParallel {
			t.Fatalf("expected DefaultMaxParallel=%d, got %d", DefaultMaxParallel, res.MaxParallel)
		}
		wantPerWorker := 30000 / DefaultMaxParallel
		if res.AllocatedBudgetPerWorker != wantPerWorker {
			t.Fatalf("expected per-worker budget %d, got %d", wantPerWorker, res.AllocatedBudgetPerWorker)
		}
	}
}
