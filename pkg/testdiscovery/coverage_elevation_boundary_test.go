// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testdiscovery

import (
	"bytes"
	"context"
	"errors"
	"hash"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingTestHash struct {
	err error
}

func (f failingTestHash) Write([]byte) (int, error) { return 0, f.err }
func (f failingTestHash) Sum(b []byte) []byte       { return b }
func (f failingTestHash) Reset()                    {}
func (f failingTestHash) Size() int                 { return 32 }
func (f failingTestHash) BlockSize() int            { return 64 }

var _ hash.Hash = failingTestHash{}

type stubImpactResolver struct {
	res ImpactResult
	err error
}

func (s stubImpactResolver) Resolve(context.Context, ImpactRequest) (ImpactResult, error) {
	return s.res, s.err
}

func initCleanGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cleanrepo\n\ngo 1.24\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(dir, "pkg", "alpha")))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(dir, "pkg", "alpha", "alpha.go"),
		[]byte("package alpha\n\nfunc Value() int { return 1 }\n"),
	))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(dir, "pkg", "alpha", "alpha_test.go"),
		[]byte("package alpha\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {\n\tif Value() != 1 {\n\t\tt.Fatal(\"unexpected\")\n\t}\n}\n"),
	))

	runGit := func(args ...string) {
		cmd := execwrap.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
	}
	runGit("init")
	runGit("config", "user.email", "ci@example.com")
	runGit("config", "user.name", "CI Runner")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return dir
}

// TestDiscoveryCacheAndEngine_Boundaries covers cache Save write errors, default cache
// path resolution, nil context fallback, nonexistent scan paths, symlink boundary checks,
// and missing candidate read errors.
func TestDiscoveryCacheAndEngine_Boundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// Cache.Save fails when target cache path is an existing directory.
	cacheDirAsFile := filepath.Join(tmpDir, "cache-is-dir")
	require.NoError(t, fileutil.EnsureDir(cacheDirAsFile))
	cache := LoadCache(cacheDirAsFile)
	cache.Set("pkg/a/a_test.go", time.Now().UTC(), []byte("package a"), []DiscoveredTarget{{Function: "TestA"}})
	require.Error(t, cache.Save())

	// resolveDiscoveryRoot handles empty root (Getwd) and nonexistent root (EvalSymlinks fallback).
	cleanWD, canonicalWD, err := resolveDiscoveryRoot("")
	require.NoError(t, err)
	assert.NotEmpty(t, cleanWD)
	assert.NotEmpty(t, canonicalWD)

	missingRoot := filepath.Join(tmpDir, "missing-root")
	cleanMissing, canonicalMissing, err := resolveDiscoveryRoot(missingRoot)
	require.NoError(t, err)
	assert.Equal(t, filepath.Clean(missingRoot), cleanMissing)
	assert.Equal(t, cleanMissing, canonicalMissing)

	// openDiscoveryCache uses default cache path when Incremental=true and CachePath=="".
	defaultCache := openDiscoveryCache(tmpDir, DiscoveryOptions{Incremental: true})
	require.NotNil(t, defaultCache)
	assert.Equal(t, filepath.Join(tmpDir, paths.ProjectDataDir, paths.CacheDir, "test_discovery.json"), defaultCache.path)

	// isPathWithinRoot fails closed when filepath.Rel cannot relate relative vs absolute path.
	assert.False(t, isPathWithinRoot("relative/child", filepath.Join(tmpDir, "abs-root")))

	// Engine.Discover handles nil context, nonexistent sub-paths, and swallowed cache.Save failure.
	projDir := filepath.Join(tmpDir, "proj")
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projDir, "pkg", "ok")))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(projDir, "pkg", "ok", "ok_test.go"),
		[]byte("package ok\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n"),
	))
	var nilCtx context.Context
	eng := NewEngine()
	targets, err := eng.Discover(nilCtx, DiscoveryOptions{
		ProjectRoot: projDir,
		Paths:       []string{"pkg/ok", "does-not-exist"},
		Incremental: true,
		CachePath:   cacheDirAsFile,
		Workers:     2,
	})
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, "TestOK", targets[0].Function)

	// collectCandidateFiles skips directories outside canonicalRoot boundary.
	otherRoot := t.TempDir()
	outsideCandidates, err := eng.collectCandidateFiles(projDir, otherRoot, DiscoveryOptions{Paths: []string{"."}})
	require.NoError(t, err)
	assert.Empty(t, outsideCandidates)

	// discoverFileTargets and runDiscoveryWorkers skip unreadable/missing candidate files cleanly.
	info, err := fileutil.Stat(filepath.Join(projDir, "pkg", "ok", "ok_test.go"))
	require.NoError(t, err)
	missingCand := fileCandidate{
		relPath: "pkg/ok/vanished_test.go",
		absPath: filepath.Join(projDir, "pkg", "ok", "vanished_test.go"),
		info:    info,
	}
	resTargets, err := eng.runDiscoveryWorkers(context.Background(), projDir, []fileCandidate{missingCand}, DiscoveryOptions{}, nil, 1)
	require.NoError(t, err)
	assert.Empty(t, resTargets)
}

// TestImpactResolution_EdgeAndPolyglotBoundaries covers nil context, missing diff ref,
// clean git diff fail-open, unparseable Go files in DAG walk, Rust/Python/Go local import
// edge branches, dedup logic, and toGoTestPatterns normalization.
func TestImpactResolution_EdgeAndPolyglotBoundaries(t *testing.T) {
	t.Parallel()

	// ensureImpactContext handles nil context cleanly.
	var nilCtx context.Context
	ctxOut, rootOut, err := ensureImpactContext(nilCtx, t.TempDir())
	require.NoError(t, err)
	assert.NotNil(t, ctxOut)
	assert.NotEmpty(t, rootOut)

	// ChangedFilesFromDiff rejects blank diffRef.
	_, err = ChangedFilesFromDiff(context.Background(), t.TempDir(), "   ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "diff ref is required")

	// ListChangedFilesSinceDiff delegates to ChangedFilesFromDiff for non-blank diffRef.
	cleanRepo := initCleanGitRepo(t)
	cleanChanged, err := ListChangedFilesSinceDiff(cleanRepo, "HEAD")
	require.NoError(t, err)
	assert.Empty(t, cleanChanged)

	// DAGImpactResolver fails open on missing diffRef+changedFiles and on empty git diff.
	resMissing, err := (DAGImpactResolver{}).Resolve(context.Background(), ImpactRequest{
		ProjectRoot: cleanRepo,
	})
	require.NoError(t, err)
	assert.True(t, resMissing.FailOpen)
	assert.Contains(t, resMissing.Reason, "missing diff ref")

	resEmptyDiff, err := (DAGImpactResolver{}).Resolve(context.Background(), ImpactRequest{
		ProjectRoot: cleanRepo,
		DiffRef:     "HEAD",
	})
	require.NoError(t, err)
	assert.True(t, resEmptyDiff.FailOpen)
	assert.Contains(t, resEmptyDiff.Reason, "empty or unavailable changed-file set")

	// Cancelled context propagates through BuildPackageDAG -> ResolveImpactedTestPackages -> mapDAGImpact.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = (DAGImpactResolver{}).Resolve(canceledCtx, ImpactRequest{
		ProjectRoot:  cleanRepo,
		ChangedFiles: []string{"pkg/alpha/alpha.go"},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)

	// BuildPackageDAG tolerates non-existent root (EvalSymlinks fallback + walkErr swallow).
	missingDAG, err := BuildPackageDAG(context.Background(), filepath.Join(t.TempDir(), "nonexistent-root"))
	require.NoError(t, err)
	assert.Empty(t, missingDAG.TestPackages())
}

// TestImpactPolyglotDAGAndImportExtraction_Boundaries covers unparseable Go files in DAG walk,
// Rust/Python/Go local import edge branches, dedup logic, and toGoTestPatterns normalization.
func TestImpactPolyglotDAGAndImportExtraction_Boundaries(t *testing.T) {
	t.Parallel()

	// BuildPackageDAG handles unparseable Go files, Rust sources/tests, Python *_test.py,
	// unknown extensions, and go.mod without module line.
	polyRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "go.mod"), []byte("// empty mod file\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polyRoot, "pkg", "broken")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "pkg", "broken", "bad.go"), []byte("package broken\nimport (\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polyRoot, "crate", "src", "core")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polyRoot, "crate", "tests")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "crate", "src", "core", "mod.rs"), []byte("pub fn ok() {}\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "crate", "src", "lib_test.rs"), []byte("use crate::core;\nmod missing_mod;\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "crate", "tests", "integration.rs"), []byte("use crate::core;\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polyRoot, "pyapp", "sub")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "pyapp", "sub", "helper.py"), []byte("x = 1\n")))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(polyRoot, "pyapp", "sub", "suite_test.py"),
		[]byte("from .helper import a\nfrom .helper import b\nfrom .missing import c\nfrom ... import root_only\n"),
	))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(polyRoot, "docs")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(polyRoot, "docs", "notes.txt"), []byte("plain text\n")))

	polyDAG, err := BuildPackageDAG(context.Background(), polyRoot)
	require.NoError(t, err)
	testPkgs := polyDAG.TestPackages()
	assert.Contains(t, testPkgs, "crate/src")
	assert.Contains(t, testPkgs, "crate/tests")
	assert.Contains(t, testPkgs, "pyapp/sub")

	// TransitiveImporters skips blank/dot/duplicate seeds cleanly.
	closure := polyDAG.TransitiveImporters([]string{"", ".", "crate/src/core", "crate/src/core"})
	assert.Contains(t, closure, "crate/src/core")
	assert.Contains(t, closure, "crate/src")

	// seedPackagesFromFiles deduplicates multiple files in the same package.
	seeds := seedPackagesFromFiles([]string{"pkg/a/one.go", "pkg/a/two.go", "root.go"})
	assert.Equal(t, []string{"pkg/a"}, seeds)

	// toGoTestPatterns skips empty strings, normalizes "...", and deduplicates entries.
	patterns := toGoTestPatterns([]string{"", "   ", "...", "./pkg/a", "pkg/a"})
	assert.Equal(t, []string{"./...", "./pkg/a"}, patterns)

	// unparseableSeedReason flags unreadable/missing changed .go file.
	reason, hit := unparseableSeedReason(polyRoot, []string{"pkg/missing/deleted.go"})
	assert.True(t, hit)
	assert.Contains(t, reason, "unreadable changed file")

	// extractGoLocalImports edge cases: syntax error, empty modulePath, exact module import, duplicate import.
	_, ok := extractGoLocalImports("pkg/x/x.go", []byte("not valid go"), "example.com/mod")
	assert.False(t, ok)

	noModImports, ok := extractGoLocalImports("pkg/x/x.go", []byte("package x\nimport \"fmt\"\n"), "")
	assert.True(t, ok)
	assert.Empty(t, noModImports)

	goSrc := []byte(`package x
import (
	_ "example.com/mod"
	a "example.com/mod/pkg/dep"
	b "example.com/mod/pkg/dep"
)
`)
	goImports, ok := extractGoLocalImports("pkg/x/x.go", goSrc, "example.com/mod")
	assert.True(t, ok)
	assert.Equal(t, []string{"pkg/dep"}, goImports)

	// Direct extractPythonLocalImports relative edge cases: dot-parent to root & nonexistent module.
	pyImports := extractPythonLocalImports(
		"pyapp/sub/suite_test.py",
		[]byte("from .. import x\nfrom ... import y\nfrom .ghost import z\nfrom .helper import a\nfrom .helper import b\n"),
		polyRoot,
	)
	assert.Contains(t, pyImports, "pyapp/sub/helper")
}

// TestReceiptAndExecuteImpactedRun_Boundaries covers writeHashParts error propagation,
// PassReceiptCache.Save write failure, DefaultGoTestRunner nil-context fast-path,
// ExecuteImpactedRun nil context / PlanImpactedRun error / default runner / fail-open skip /
// receipt save failure, and PlanImpactedRun ImpactedPackages fallback.
func TestReceiptAndExecuteImpactedRun_Boundaries(t *testing.T) {
	// Not parallel because one subcase temporarily swaps package-level DefaultImpactResolver.
	tmpDir := t.TempDir()

	// writeHashParts surfaces underlying hash.Hash write error.
	hashErr := errors.New("hash sink fault")
	err := writeHashParts(failingTestHash{err: hashErr}, []byte("part-1"))
	require.ErrorIs(t, err, hashErr)

	// PassReceiptCache.Save fails cleanly when path is an existing directory.
	receiptDirAsFile := filepath.Join(tmpDir, "receipt-dir-collision")
	require.NoError(t, fileutil.EnsureDir(receiptDirAsFile))
	rc := LoadPassReceiptCache(receiptDirAsFile)
	require.NoError(t, rc.RecordPass("pkg/a", "abc123", time.Now().UTC()))
	saveErr := rc.Save()
	require.Error(t, saveErr)
	assert.Contains(t, saveErr.Error(), "failed writing receipt cache")

	// DefaultGoTestRunner handles nil context with empty package slice without spawning subprocesses.
	var nilCtx context.Context
	require.NoError(t, DefaultGoTestRunner(nilCtx, tmpDir, nil, 0, nil))

	// ExecuteImpactedRun handles nil context and propagates PlanImpactedRun validation error.
	_, err = ExecuteImpactedRun(nilCtx, ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{ProjectRoot: tmpDir},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "diff ref or changed files are required")

	// ExecuteImpactedRun with default runner (Runner == nil) executes real hermetic Go module and writes receipts.
	modRoot := createHermeticGoModule(t)
	var out bytes.Buffer
	execRes, err := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  modRoot,
			ChangedFiles: []string{"pkg/ok/ok.go"},
		},
		Timeout: 30 * time.Second,
		Output:  &out,
	})
	require.NoError(t, err)
	require.NotNil(t, execRes)
	assert.Equal(t, []string{"pkg/ok"}, execRes.Passed)
	assert.True(t, execRes.ReceiptsSaved)

	// ExecuteImpactedRun fails when cache.Save fails (CachePath points to an existing directory).
	_, err = ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  modRoot,
			ChangedFiles: []string{"pkg/ok/ok.go"},
			Force:        true,
			CachePath:    receiptDirAsFile,
		},
		Runner: func(context.Context, string, []string, time.Duration, io.Writer) error {
			return nil
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed persisting pass receipts")
}

// TestPlanAndExecuteImpactedRun_StubbedResolverBoundaries covers PlanImpactedRun
// ImpactedPackages fallback, resolver error propagation, and DefaultFailOpenPackage receipt skip.
func TestPlanAndExecuteImpactedRun_StubbedResolverBoundaries(t *testing.T) {
	// Not parallel because this test temporarily swaps package-level DefaultImpactResolver.
	modRoot := createHermeticGoModule(t)
	var nilCtx context.Context

	// PlanImpactedRun and ExecuteImpactedRun with stubbed DefaultImpactResolver:
	// (a) nil context + fallback from empty Packages to ImpactedPackages,
	// (b) resolver error propagation,
	// (c) DefaultFailOpenPackage ("./...") skipped from receipt recording.
	origResolver := DefaultImpactResolver
	t.Cleanup(func() {
		DefaultImpactResolver = origResolver
	})

	DefaultImpactResolver = stubImpactResolver{
		res: ImpactResult{
			Packages:         nil,
			ImpactedPackages: []string{"./pkg/ok"},
			SeedPackages:     []string{"./pkg/ok"},
			ChangedFiles:     []string{"pkg/ok/ok.go"},
		},
	}
	plan, err := PlanImpactedRun(nilCtx, ImpactedRunOptions{
		ProjectRoot:  modRoot,
		ChangedFiles: []string{"pkg/ok/ok.go"},
		Force:        true,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"pkg/ok"}, plan.ImpactedPackages)
	assert.Equal(t, []string{"pkg/ok"}, plan.ToRun)

	resolverFault := errors.New("resolver unavailable")
	DefaultImpactResolver = stubImpactResolver{err: resolverFault}
	_, err = PlanImpactedRun(context.Background(), ImpactedRunOptions{
		ProjectRoot:  modRoot,
		ChangedFiles: []string{"pkg/ok/ok.go"},
	})
	require.ErrorIs(t, err, resolverFault)

	DefaultImpactResolver = stubImpactResolver{
		res: ImpactResult{
			Packages:         []string{DefaultFailOpenPackage},
			ImpactedPackages: []string{DefaultFailOpenPackage},
			FailOpen:         true,
			Reason:           "forced fail-open verification",
		},
	}
	failOpenExec, err := ExecuteImpactedRun(context.Background(), ImpactedExecuteOptions{
		ImpactedRunOptions: ImpactedRunOptions{
			ProjectRoot:  modRoot,
			ChangedFiles: []string{"pkg/ok/ok.go"},
		},
		Runner: func(context.Context, string, []string, time.Duration, io.Writer) error {
			return nil
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{DefaultFailOpenPackage}, failOpenExec.Passed)
	assert.False(t, failOpenExec.ReceiptsSaved)
}
