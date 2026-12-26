// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package prime

import (
	"context"
	"errors"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type midScanCancelContext struct {
	context.Context
	done   chan struct{}
	calls  int
	failAt int
}

func newMidScanCancelContext(failAt int) *midScanCancelContext {
	done := make(chan struct{})
	close(done)
	return &midScanCancelContext{
		Context: context.Background(),
		done:    done,
		failAt:  failAt,
	}
}

func (c *midScanCancelContext) Done() <-chan struct{} {
	return c.done
}

func (c *midScanCancelContext) Err() error {
	c.calls++
	if c.calls >= c.failAt {
		return context.Canceled
	}
	return nil
}

func TestPrime_LockAndArtifactPersistenceBoundaries(t *testing.T) {
	t.Parallel()

	// 1. Directory at .zqk/lock/prime.lock deterministically blocks lock acquisition (EISDIR).
	lockBlocked := t.TempDir()
	lockDirPath := filepath.Join(lockBlocked, paths.ProjectDataDir, LockDir, PrimeLockFile)
	if err := fileutil.MkdirAll(lockDirPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir lock blocker: %v", err)
	}
	if _, err := NewEngine(lockBlocked).Prime(context.Background(), PrimeOptions{}); err == nil || !strings.Contains(err.Error(), "failed to acquire prime lock") {
		t.Fatalf("expected prime lock acquisition error, got %v", err)
	}

	// 2. Directory at .zqk/cache/ast_symbols.json deterministically blocks AST index persistence.
	astBlocked := t.TempDir()
	astBlockerPath := filepath.Join(astBlocked, paths.ProjectDataDir, paths.CacheDir, ASTSymbolsCacheFile)
	if err := fileutil.MkdirAll(astBlockerPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir ast blocker: %v", err)
	}
	if _, err := NewEngine(astBlocked).Prime(context.Background(), PrimeOptions{}); err == nil || !strings.Contains(err.Error(), "failed to persist AST symbol index") {
		t.Fatalf("expected AST symbol index persistence error, got %v", err)
	}

	// 3. Directory at .zqk/cache/prime_manifest.json deterministically blocks manifest persistence.
	manifestBlocked := t.TempDir()
	manifestBlockerPath := filepath.Join(manifestBlocked, paths.ProjectDataDir, paths.CacheDir, PrimeManifestFile)
	if err := fileutil.MkdirAll(manifestBlockerPath, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir manifest blocker: %v", err)
	}
	if _, err := NewEngine(manifestBlocked).Prime(context.Background(), PrimeOptions{}); err == nil || !strings.Contains(err.Error(), "failed to persist prime manifest") {
		t.Fatalf("expected prime manifest persistence error, got %v", err)
	}
}

func TestPrime_ScanMidRunCancellationAndFallbackBoundaries(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	goFile := filepath.Join(repoDir, "sample.go")
	src := `package sample

import "fmt"

func Hello() { _ = fmt.Sprint("hi") }
`
	if err := fileutil.WriteFile(goFile, []byte(src), paths.FilePerm644); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}

	// Mid-scan cancellation inside Prime returns context.Canceled cleanly.
	ctx := newMidScanCancelContext(2)
	if _, err := NewEngine(repoDir).Prime(ctx, PrimeOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during AST scan, got %v", err)
	}

	// Missing files are skipped, relative root with absolute file triggers filepath.Rel fallback,
	// and import GenDecl exercises the default branch of extractGenDeclSymbols.
	missingFile := filepath.Join(repoDir, "missing.go")
	records, stats, totalLines, err := scanAndExtractASTSymbols(
		context.Background(),
		"relative/non-matching-root",
		[]string{missingFile, goFile},
	)
	if err != nil {
		t.Fatalf("scanAndExtractASTSymbols unexpected error: %v", err)
	}
	if stats.Functions != 1 || totalLines == 0 || len(records) != 1 {
		t.Fatalf("unexpected scan results: records=%+v stats=%+v lines=%d", records, stats, totalLines)
	}
	if records[0].File != goFile {
		t.Fatalf("expected fallback to absolute path %q, got %q", goFile, records[0].File)
	}
}

func TestVerifyPrimeBoundaries_GitErrorsAndTrackedModifications(t *testing.T) {
	t.Parallel()

	// 1. runGitStatus failure inside verifyPrimeBoundaries when directory is not a git repo.
	if err := verifyPrimeBoundaries(t.TempDir(), true, true, ""); err == nil || !strings.Contains(err.Error(), "git status check failed") {
		t.Fatalf("expected git status failure error, got %v", err)
	}

	// 2. Real git repo with a modified tracked file triggers errTrackedFilesModified.
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := testkit.ManagedCommand(t, t.Context(), "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}

	runGit("init")
	runGit("config", "user.name", "ZQK Test")
	runGit("config", "user.email", "test@zqk.dev")

	mainPath := filepath.Join(repoDir, "main.go")
	if err := fileutil.WriteFile(mainPath, []byte("package main\nfunc main() {}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write initial main.go: %v", err)
	}
	runGit("add", "main.go")
	runGit("commit", "-m", "init")

	// Modify tracked file after baseline snapshot to simulate boundary violation.
	if err := fileutil.WriteFile(mainPath, []byte("package main\nfunc main() { println(1) }\n"), paths.FilePerm644); err != nil {
		t.Fatalf("modify main.go: %v", err)
	}
	err := verifyPrimeBoundaries(repoDir, true, true, "")
	if err == nil || !strings.Contains(err.Error(), errTrackedFilesModified) {
		t.Fatalf("expected tracked modification violation error, got %v", err)
	}
}

func TestExtractDeclSymbols_MismatchedSpecTypes(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()
	var stats ASTSymbolStats

	typeRecords := extractTypeDeclSymbols(fset, []ast.Spec{&ast.ImportSpec{}}, "sample.go", &stats)
	if len(typeRecords) != 0 || stats.Total != 0 {
		t.Fatalf("expected empty type records for non-TypeSpec, got %+v stats=%+v", typeRecords, stats)
	}

	valRecords := extractValueDeclSymbols(fset, []ast.Spec{&ast.ImportSpec{}}, "sample.go", KindVar, &stats.Variables, &stats.Total)
	if len(valRecords) != 0 || stats.Total != 0 || stats.Variables != 0 {
		t.Fatalf("expected empty value records for non-ValueSpec, got %+v stats=%+v", valRecords, stats)
	}
}
