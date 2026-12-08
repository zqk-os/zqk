package policy

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPolicySecretsAndRunGatesEdgePaths(t *testing.T) {
	ctx := context.Background()

	// 1. ResolveProjectRoot falls back to os.Getwd() when ProjectRoot is empty.
	wd, err := ResolveProjectRoot(RunOptions{})
	if err != nil || wd == "" {
		t.Fatalf("ResolveProjectRoot empty = (%q, %v)", wd, err)
	}

	// 2. SecretsGate.Run with explicit opts.Files (relative path, missing file, canceled context).
	root := t.TempDir()
	cleanFile := filepath.Join(root, "clean.txt")
	if err := fileutil.WriteFile(cleanFile, []byte("no credentials here\n"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile clean.txt: %v", err)
	}
	gate := &SecretsGate{}
	res, err := gate.Run(ctx, RunOptions{
		ProjectRoot: root,
		Files:       []string{"clean.txt", "does-not-exist.txt"},
	})
	if err != nil || !res.Passed {
		t.Fatalf("SecretsGate explicit files = (%+v, %v)", res, err)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := gate.Run(canceledCtx, RunOptions{ProjectRoot: root, Files: []string{"clean.txt"}}); err == nil {
		t.Fatalf("expected error on canceled context with opts.Files")
	}

	// 3. SecretsGate.Run in WalkDir mode with excluded dir (.zqk-cache), binary ext (.png), and canceled context.
	if err := fileutil.MkdirAll(filepath.Join(root, ".zqk-cache"), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll .zqk-cache: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, ".zqk-cache", "ignored.txt"), []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile ignored.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "icon.png"), []byte{0x89, 0x50, 0x4e, 0x47}, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile icon.png: %v", err)
	}
	resWalk, err := gate.Run(ctx, RunOptions{ProjectRoot: root})
	if err != nil || !resWalk.Passed {
		t.Fatalf("SecretsGate walk = (%+v, %v)", resWalk, err)
	}
	if _, err := gate.Run(canceledCtx, RunOptions{ProjectRoot: root}); err != nil {
		t.Fatalf("SecretsGate walk canceled should swallow context.Canceled, got %v", err)
	}

	// 4. RunGates with unknown gate and with "all" on a clean temp dir.
	results, ok := RunGates(ctx, RunOptions{ProjectRoot: root}, "nonexistent-gate")
	if ok || len(results) != 1 || results[0].Passed {
		t.Fatalf("RunGates unknown gate = (%+v, %v)", results, ok)
	}
	allResults, _ := RunGates(ctx, RunOptions{ProjectRoot: root}, "all")
	if len(allResults) != len(Registry) {
		t.Fatalf("RunGates(all) count = %d, want %d", len(allResults), len(Registry))
	}
}
