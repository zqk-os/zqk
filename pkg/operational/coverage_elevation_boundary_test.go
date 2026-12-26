// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package operational

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type covElevStubStorageProvider struct {
	storage.ObjectStorageProvider
	countFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (int, error)
}

func (s covElevStubStorageProvider) Count(ctx context.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (int, error) {
	return s.countFn(ctx, secCtx, filter)
}

func covElevOpTestEnv(t *testing.T) (context.Context, *pkgctx.SecurityContext, string) {
	t.Helper()
	return context.Background(), pkgctx.NewSystemSecurityContext(), t.TempDir()
}

func TestCoverageElevation_CongruenceRunInternalSuccessAndDiskErrors(t *testing.T) {
	t.Parallel()

	ctx, secCtx, _ := covElevOpTestEnv(t)

	t.Run("run_populates_internal_counts_and_skips_files_and_internal_dir", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		procDir := datacell.ProcessPrimaryDir(root)
		if err := fileutil.MkdirAll(filepath.Join(procDir, internalDirName), paths.DirPerm750); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(procDir, internalDirName, "schema.yaml"), []byte("id: s\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		// Non-directory file directly under .zqk/process must be skipped.
		if err := fileutil.WriteFile(filepath.Join(procDir, "README.txt"), []byte("notes"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		goalsDir := filepath.Join(procDir, "goals")
		if err := fileutil.MkdirAll(goalsDir, paths.DirPerm750); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(goalsDir, "g1.yaml"), []byte("id: G1\n"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		// AppleDouble file must be skipped by walkProcessDirYAMLCount.
		if err := fileutil.WriteFile(filepath.Join(goalsDir, "._g1.yaml"), []byte("appledouble"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}

		stubBin := filepath.Join(root, "zqk-stub.sh")
		script := "#!/bin/sh\nprintf '{\"counts_by_kind\":{\"goal\":1},\"total_objects\":1}\\n'\n"
		if err := fileutil.WriteFile(stubBin, []byte(script), paths.FilePerm755); err != nil {
			t.Fatal(err)
		}

		report, err := Run(ctx, nil, secCtx, RunOptions{
			ProjectRoot:                root,
			IncludeInternal:            true,
			ZQKBin:                     stubBin,
			InternalTimeout:            5 * time.Second,
			ObjectCountByKindFromCache: map[string]int{"goal": 1},
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if report.TotalInternal != 1 || report.InternalCountByKind["goal"] != 1 {
			t.Fatalf("expected internal counts populated, got total=%d map=%v", report.TotalInternal, report.InternalCountByKind)
		}
		if report.DiskCountByDir["goals"] != 1 || report.TotalDisk != 1 {
			t.Fatalf("expected 1 goal YAML (skipping AppleDouble and _internal), got disk=%v total=%d", report.DiskCountByDir, report.TotalDisk)
		}
	})

	t.Run("run_returns_error_when_process_path_is_regular_file", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		procPath := datacell.ProcessPrimaryDir(root)
		if err := fileutil.MkdirAll(filepath.Dir(procPath), paths.DirPerm750); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(procPath, []byte("not-a-dir"), paths.FilePerm600); err != nil {
			t.Fatal(err)
		}
		if _, err := Run(ctx, nil, secCtx, RunOptions{ProjectRoot: root}); err == nil {
			t.Fatal("expected ReadDir error when .zqk/process is a regular file")
		}
	})
}

func TestCoverageElevation_WalkYAMLAndPopulateObjectCountErrors(t *testing.T) {
	t.Parallel()

	ctx, secCtx, root := covElevOpTestEnv(t)

	// Missing directory triggers IsNotExist skip branch cleanly.
	cnt, err := walkProcessDirYAMLCount(filepath.Join(root, "does-not-exist"))
	if err != nil || cnt != 0 {
		t.Fatalf("expected (0, nil) for missing dir, got (%d, %v)", cnt, err)
	}

	// Non-IsNotExist error: ENOTDIR via regularFile/child.
	regFile := filepath.Join(root, "regular.file")
	if err := fileutil.WriteFile(regFile, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if _, err := walkProcessDirYAMLCount(filepath.Join(regFile, "child")); err == nil {
		t.Fatal("expected ENOTDIR error from walkProcessDirYAMLCount")
	}

	// populateObjectCounts tolerates per-kind storageProvider.Count errors and records succeeding kinds.
	report := &CongruenceReport{
		ObjectCountByKind: make(map[string]int),
		ObjectCountByDir:  make(map[string]int),
	}
	stubSP := covElevStubStorageProvider{
		countFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (int, error) {
			if f.Kind == "goal" {
				return 4, nil
			}
			return 0, errors.New("simulated count error")
		},
	}
	if err := populateObjectCounts(ctx, stubSP, secCtx, RunOptions{ProjectRoot: root}, report); err != nil {
		t.Fatalf("populateObjectCounts failed: %v", err)
	}
	if report.ObjectCountByKind["goal"] != 4 || report.TotalObject != 4 {
		t.Fatalf("expected goal=4 total=4, got kind=%v total=%d", report.ObjectCountByKind, report.TotalObject)
	}
}

func TestCoverageElevation_SnapshotScopeAndWalkErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// planWalkRootsFull on missing directory returns ReadDir error.
	if _, _, err := planWalkRootsFull(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error from planWalkRootsFull on missing dir")
	}

	// collectRootLevelSnapshotFiles on missing directory returns ReadDir error.
	if err := collectRootLevelSnapshotFiles(ctx, filepath.Join(t.TempDir(), "missing"), &FilesystemProjectSnapshot{}); err == nil {
		t.Fatal("expected error from collectRootLevelSnapshotFiles on missing dir")
	}

	// planParallelWalkRoots FSSnapshotScopeZqkAndDocs:
	// 1) e1 != nil when .zqk is a self-referential symlink loop (ELOOP != ENOENT).
	loopRoot1 := t.TempDir()
	if err := os.Symlink(paths.ProjectDataDir, filepath.Join(loopRoot1, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := planParallelWalkRoots(loopRoot1, FSSnapshotScopeZqkAndDocs); err == nil {
		t.Fatal("expected ELOOP error on .zqk in planParallelWalkRoots")
	}

	// 2) e1 == nil, e2 != nil when docs is a self-referential symlink loop.
	loopRoot2 := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(loopRoot2, paths.ProjectDataDir), paths.DirPerm750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(paths.DocsDir, filepath.Join(loopRoot2, paths.DocsDir)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := planParallelWalkRoots(loopRoot2, FSSnapshotScopeZqkAndDocs); err == nil {
		t.Fatal("expected ELOOP error on docs in planParallelWalkRoots")
	}

	// walkSnapshotSubtree error branches: missing dir and canceled ctx.
	if _, err := walkSnapshotSubtree(ctx, t.TempDir(), filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected walkSnapshotSubtree error for missing dir")
	}
	cancelDir := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(cancelDir, "a.txt"), []byte("1"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := walkSnapshotSubtree(cctx, cancelDir, cancelDir); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from walkSnapshotSubtree, got %v", err)
	}
}

func TestCoverageElevation_AddRegularFileAndVolumeBlockSize(t *testing.T) {
	t.Parallel()

	// addRegularFileToSeg ignores path == rootAbs (rel == ".").
	root := t.TempDir()
	seg := newFsSegAgg()
	addRegularFileToSeg(root, seg, root, nil, nil)
	if seg.files != 0 {
		t.Fatalf("expected 0 files when path == rootAbs, got %d", seg.files)
	}

	// unsignedBlockSize negative and positive signed/unsigned cases.
	if got, ok := unsignedBlockSize(int64(-4096)); ok || got != 0 {
		t.Fatalf("expected (0, false) for int64(-4096), got (%d, %v)", got, ok)
	}
	if got, ok := unsignedBlockSize(int32(-1)); ok || got != 0 {
		t.Fatalf("expected (0, false) for int32(-1), got (%d, %v)", got, ok)
	}
	if got, ok := unsignedBlockSize(uint64(4096)); !ok || got != 4096 {
		t.Fatalf("expected (4096, true) for uint64(4096), got (%d, %v)", got, ok)
	}
}

type covElevCountdownCtx struct {
	context.Context
	cancelAfter int32
	calls       atomic.Int32
	closedCh    chan struct{}
}

func newCovElevCountdownCtx(cancelAfter int32) *covElevCountdownCtx {
	ch := make(chan struct{})
	close(ch)
	return &covElevCountdownCtx{
		Context:     context.Background(),
		cancelAfter: cancelAfter,
		closedCh:    ch,
	}
}

func (c *covElevCountdownCtx) Done() <-chan struct{} {
	if c.calls.Add(1) >= c.cancelAfter {
		return c.closedCh
	}
	return nil
}

func (c *covElevCountdownCtx) Err() error {
	if c.calls.Load() >= c.cancelAfter {
		return context.Canceled
	}
	return nil
}

func TestCoverageElevation_ParallelSnapshotWorkersAndSubtreeWalkError(t *testing.T) {
	// Serial: temporarily lowers GOMAXPROCS to exercise g < DefaultFSSnapshotParallelism.
	prev := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(prev)

	if got := parallelFSSnapshotWorkers(); got != 2 {
		t.Fatalf("expected parallelFSSnapshotWorkers() == 2 under GOMAXPROCS(2), got %d", got)
	}

	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := fileutil.MkdirAll(sub, paths.DirPerm750); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(sub, "a.txt"), []byte("payload"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	// Cancel deterministically on the 3rd Done() check (inside walkSnapshotSubtree)
	// so the worker acquires sem and returns walkErr into setErr(walkErr).
	snap := &FilesystemProjectSnapshot{
		ByTopLevel: make(map[string]*FilesystemBucketStats),
		ZqkByChild: make(map[string]*FilesystemBucketStats),
	}
	err := runFilesystemProjectSnapshotParallel(newCovElevCountdownCtx(3), root, snap, FSSnapshotScopeFull)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from worker walkErr, got %v", err)
	}

	// Also verify healthy parallel completion under lowered GOMAXPROCS.
	okSnap := &FilesystemProjectSnapshot{
		ByTopLevel: make(map[string]*FilesystemBucketStats),
		ZqkByChild: make(map[string]*FilesystemBucketStats),
	}
	if err := runFilesystemProjectSnapshotParallel(context.Background(), root, okSnap, FSSnapshotScopeFull); err != nil {
		t.Fatalf("unexpected parallel snapshot error: %v", err)
	}
	if okSnap.TotalFiles != 1 {
		t.Fatalf("expected 1 file in okSnap, got %d", okSnap.TotalFiles)
	}
}
