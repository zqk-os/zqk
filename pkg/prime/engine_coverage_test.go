package prime

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEngine_SetMaxDuration_And_PrimeEdgeCases(t *testing.T) {
	eng := NewEngine("")
	orig := eng.maxDuration
	eng.SetMaxDuration(0)
	if eng.maxDuration != orig {
		t.Fatalf("SetMaxDuration(0) should be no-op, got %v", eng.maxDuration)
	}
	eng.SetMaxDuration(-5 * time.Second)
	if eng.maxDuration != orig {
		t.Fatalf("SetMaxDuration(-5s) should be no-op, got %v", eng.maxDuration)
	}
	eng.SetMaxDuration(42 * time.Second)
	if eng.maxDuration != 42*time.Second {
		t.Fatalf("expected maxDuration=42s, got %v", eng.maxDuration)
	}

	// Cancelled context fails immediately
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.Prime(ctx, PrimeOptions{}); err == nil {
		t.Fatal("expected error on cancelled context")
	}

	// Empty project root fails
	emptyEng := &Engine{maxDuration: DefaultMaxPrimingDuration}
	if _, err := emptyEng.Prime(context.Background(), PrimeOptions{}); err == nil {
		t.Fatal("expected error for empty project root")
	}

	// opts.ProjectRoot override with Go source covering pointer + value receiver AST extraction
	tmpDir := t.TempDir()
	src := `package sample

type Widget struct{ Name string }
func (w *Widget) PtrMethod() {}
func (w Widget) ValMethod() {}
`
	if err := fileutil.WriteFile(filepath.Join(tmpDir, "widget.go"), []byte(src), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	res, err := eng.Prime(context.Background(), PrimeOptions{ProjectRoot: tmpDir})
	if err != nil {
		t.Fatalf("Prime with opts.ProjectRoot failed: %v", err)
	}
	if res == nil || res.FilesScanned < 1 || !res.Success {
		t.Fatalf("expected successful prime with >=1 file scanned, got %+v", res)
	}
}

func TestHasTrackedFileModifications_AllBranches(t *testing.T) {
	// Identical status -> false
	if hasTrackedFileModifications(" M a.go\n", " M a.go\n") {
		t.Fatal("expected false for identical tracked status")
	}
	// Untracked files and short lines ignored -> false
	if hasTrackedFileModifications("", "\nx\n?? untracked.go\n") {
		t.Fatal("expected false for untracked/short lines")
	}
	// Modifications inside .zqk/ ignored -> false
	if hasTrackedFileModifications("", " M .zqk/cache/index.json\n M .zqk\n") {
		t.Fatal("expected false for .zqk/ modifications")
	}
	// New tracked file modification -> true
	if !hasTrackedFileModifications(" M a.go\n", " M a.go\n M b.go\n") {
		t.Fatal("expected true for newly modified tracked file b.go")
	}
	// Changed status code on existing tracked file -> true
	if !hasTrackedFileModifications(" M a.go\n", "MM a.go\n") {
		t.Fatal("expected true when tracked status code changed")
	}
}

func TestVerifyNoOrphanedStateOutsideZqk_EdgeCases(t *testing.T) {
	// Non-existent dir returns nil
	if err := verifyNoOrphanedStateOutsideZqk(filepath.Join(t.TempDir(), "does-not-exist")); err != nil {
		t.Fatalf("expected nil for missing dir, got %v", err)
	}

	// .zqk and .git ignored; .lock / .tmp / zqk_tmp_ rejected
	for _, orphan := range []string{"stale.lock", "leftover.tmp", "zqk_tmp_123"} {
		dir := t.TempDir()
		_ = fileutil.MkdirAll(filepath.Join(dir, paths.ProjectDataDir), paths.DirPerm755)
		_ = fileutil.MkdirAll(filepath.Join(dir, ".git"), paths.DirPerm755)
		_ = fileutil.WriteFile(filepath.Join(dir, orphan), []byte("x"), paths.FilePerm644)
		if err := verifyNoOrphanedStateOutsideZqk(dir); err == nil {
			t.Errorf("expected orphan error for %s, got nil", orphan)
		}
	}
}
