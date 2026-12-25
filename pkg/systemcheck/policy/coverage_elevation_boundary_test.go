package policy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func chmodWithCleanup(t *testing.T, target string, mode, restore os.FileMode) {
	t.Helper()
	if err := os.Chmod(target, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if restoreErr := os.Chmod(target, restore); restoreErr != nil {
			t.Logf("cleanup chmod %s: %v", target, restoreErr)
		}
	})
}

func TestDocLinksGate_EmptyAndUnreadableQuadrant(t *testing.T) {
	root := t.TempDir()
	docsDir := filepath.Join(root, "docs")
	for _, q := range []string{"tutorials", "howto", "manual", "explanation"} {
		qDir := filepath.Join(docsDir, q)
		if err := fileutil.MkdirAll(qDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if q != "howto" {
			if err := fileutil.WriteFile(filepath.Join(qDir, "doc.md"), []byte("# doc\n"), paths.FilePerm644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := fileutil.WriteFile(filepath.Join(docsDir, "INDEX.md"), []byte("[T](tutorials/doc.md)\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "CONTRIBUTING.md"), []byte("# C\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "CODE_OF_CONDUCT.md"), []byte("# COC\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, ".github"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, ".github", "PULL_REQUEST_TEMPLATE.md"), []byte("# PR\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Empty quadrant (howto has only a non-md file) triggers mdCount == 0 violation.
	if err := fileutil.WriteFile(filepath.Join(docsDir, "howto", "notes.txt"), []byte("not md"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Unreadable quadrant triggers ReadDir error violation (when running as non-root).
	if os.Geteuid() != 0 {
		chmodWithCleanup(t, filepath.Join(docsDir, "manual"), 0o000, paths.DirPerm755)
	}

	gate := &DocLinksGate{}
	res, err := gate.Run(context.Background(), RunOptions{ProjectRoot: root})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Passed || len(res.Violations) == 0 {
		t.Fatalf("expected DocLinksGate violations for empty/unreadable quadrant, got %+v", res)
	}
}

func TestFieldKeysAndScanFileLines_EdgeBoundaries(t *testing.T) {
	root := t.TempDir()
	objectsDir := filepath.Join(root, "pkg", "objects")
	if err := fileutil.MkdirAll(objectsDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	fkSrc := "package objects\nconst FieldKeyTitle = \"title\"\n"
	if err := fileutil.WriteFile(filepath.Join(objectsDir, "field_keys.go"), []byte(fkSrc), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Line referencing FieldKey alongside the literal string must be skipped.
	allowFile := filepath.Join(root, "pkg", "demo", "allow.go")
	if err := fileutil.MkdirAll(filepath.Dir(allowFile), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	allowSrc := "package demo\nconst alias = \"title\" // FieldKeyTitle\n"
	if err := fileutil.WriteFile(allowFile, []byte(allowSrc), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Oversized single line (>64KB) exercises bufio.Scanner error logging in scanFileLines.
	hugeFile := filepath.Join(root, "pkg", "demo", "huge.go")
	hugeLine := "package demo\n// " + strings.Repeat("x", 70*1024) + "\n"
	if err := fileutil.WriteFile(hugeFile, []byte(hugeLine), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	gate := &FieldKeysGate{}
	res, err := gate.Run(context.Background(), RunOptions{
		ProjectRoot: root,
		Files:       []string{allowFile, hugeFile, filepath.Join(root, "pkg", "demo", "missing.go")},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected FieldKeysGate to pass on allowed/huge/missing files, got: %v", res.Violations)
	}
}

func TestGoroutinesGate_ExemptPathsAndBrokenGitDiff(t *testing.T) {
	root := t.TempDir()
	exemptFiles := []string{
		"pkg/goroutinelabels/helper.go",
		"scripts/runner.go",
		"internal/testing/harness.go",
	}
	for _, rel := range exemptFiles {
		writeTestGoFile(t, root, rel, bareGoroutineSample("exempt", "Spawn"))
	}

	gate := &GoroutinesGate{}
	res, err := gate.Run(context.Background(), RunOptions{
		ProjectRoot: root,
		Files:       exemptFiles,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected exempt directories to pass, got: %v", res.Violations)
	}

	// Broken .git file causes git diff --cached to fail and getStagedGoFiles to return nil.
	brokenRepo := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(brokenRepo, ".git"), []byte("gitdir: /nonexistent/zqk/gitdir\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if staged := getStagedGoFiles(brokenRepo); staged != nil {
		t.Fatalf("expected nil from broken git repo, got %v", staged)
	}
}

func TestSecretsGate_ExemptFixturesWalkErrorsAndDeadline(t *testing.T) {
	root := t.TempDir()
	synthSecret := "token = " + "AKIA" + "IOSFODNN7EXAMPLE\n"
	exemptFile := filepath.Join(root, "secret_fixture_test.go")
	if err := fileutil.WriteFile(exemptFile, []byte(synthSecret), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	gate := &SecretsGate{}
	resFiles, err := gate.Run(context.Background(), RunOptions{
		ProjectRoot: root,
		Files:       []string{exemptFile},
	})
	if err != nil || !resFiles.Passed {
		t.Fatalf("expected exempt fixture in opts.Files to pass, got (%+v, %v)", resFiles, err)
	}

	resWalk, err := gate.Run(context.Background(), RunOptions{ProjectRoot: root})
	if err != nil || !resWalk.Passed {
		t.Fatalf("expected exempt fixture in WalkDir to pass, got (%+v, %v)", resWalk, err)
	}

	resMissing, err := gate.Run(context.Background(), RunOptions{ProjectRoot: filepath.Join(root, "does-not-exist")})
	if err != nil || !resMissing.Passed {
		t.Fatalf("expected non-existent root walkErr to be handled cleanly, got (%+v, %v)", resMissing, err)
	}

	expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := gate.Run(expiredCtx, RunOptions{ProjectRoot: root}); err == nil {
		t.Fatal("expected deadline error from SecretsGate walk")
	}

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	results, allPassed := RunGates(canceledCtx, RunOptions{ProjectRoot: root, Files: []string{"clean.txt"}}, "secrets")
	if allPassed || len(results) != 1 || results[0].Passed {
		t.Fatalf("expected RunGates to capture gate execution error, got (%+v, %v)", results, allPassed)
	}
}

func TestScanFileForSecrets_UnreadableAndRelativeRootFallback(t *testing.T) {
	root := t.TempDir()
	leakPath := filepath.Join(root, "leak.txt")
	synthSecret := "key=" + "AKIA" + "IOSFODNN7EXAMPLE"
	if err := fileutil.WriteFile(leakPath, []byte(synthSecret), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Relative root with absolute filePath forces filepath.Rel error fallback.
	hits, err := scanFileForSecrets(leakPath, "relative-root")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0], leakPath) {
		t.Fatalf("expected fallback path in hit, got %v", hits)
	}

	// Unreadable regular file triggers fileutil.Open error after Stat succeeds.
	if os.Geteuid() != 0 {
		noRead := filepath.Join(root, "noread.txt")
		if err := fileutil.WriteFile(noRead, []byte("secret"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		chmodWithCleanup(t, noRead, 0o000, paths.FilePerm600)
		if _, err := scanFileForSecrets(noRead, root); err == nil {
			t.Fatal("expected open error for unreadable file")
		}
	}
}

func TestStorageBoundariesGate_RootFileParseErrorAndWalkError(t *testing.T) {
	root := t.TempDir()
	storageDir := filepath.Join(root, "pkg", "storage")
	brokenDir := filepath.Join(storageDir, "broken")
	if err := fileutil.MkdirAll(brokenDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	if err := fileutil.WriteFile(filepath.Join(storageDir, "root.go"), []byte("package storage\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(brokenDir, "bad_syntax.go"), []byte("package broken\nimport (\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	if os.Geteuid() != 0 {
		unreadableDir := filepath.Join(storageDir, "unreadable")
		if err := fileutil.MkdirAll(unreadableDir, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		chmodWithCleanup(t, unreadableDir, 0o000, paths.DirPerm755)
	}

	gate := &StorageBoundariesGate{}
	res, err := gate.Run(context.Background(), RunOptions{ProjectRoot: root})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.Passed {
		t.Fatalf("expected StorageBoundariesGate to tolerate syntax/walk errors with zero boundary violations, got: %v", res.Violations)
	}
}
