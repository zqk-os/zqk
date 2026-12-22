package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestPathCacheCoverage_BuildsAliasesAndStreamDirectories(t *testing.T) {
	if got := BuildPathAliasMapForProject(""); got != nil {
		t.Errorf("empty project alias map = %v", got)
	}
	BuildPathAliasCacheForProject("")
	if err := EnsurePathAliasCacheReady(""); err != nil {
		t.Errorf("empty project readiness = %v", err)
	}

	root := t.TempDir()
	mediumPathWrite(t, filepath.Join(root, "config", "zqk.yaml"), "paths:\n  aliases:\n    coverage_alias: coverage/custom\n    \"\": ignored\n")
	aliases := BuildPathAliasMapForProject(root)
	if len(aliases) == 0 {
		t.Fatal("alias map is empty")
	}
	for alias, target := range paths.DefaultPathAliases() {
		if _, ok := aliases[alias]; !ok && target != "" {
			t.Errorf("default alias %q missing", alias)
		}
	}
	for _, kind := range StreamStorageEnabledKindsList() {
		target, ok := aliases["streams/"+kind]
		if !ok {
			t.Errorf("stream alias for %s missing", kind)
			continue
		}
		if !strings.HasSuffix(filepath.ToSlash(target), "/"+kind) {
			t.Errorf("stream alias for %s = %q", kind, target)
		}
	}

	if err := EnsurePathAliasCacheReady(root); err != nil {
		t.Fatalf("prepare path cache: %v", err)
	}
	if info, err := fileutil.Stat(filepath.Join(root, paths.ProjectDataDir, paths.StateDir)); err != nil || !info.IsDir() {
		t.Errorf("state directory missing: %v", err)
	}
	BuildStreamPathCache(root)

	if dir, err := GetStreamSegmentDir("", "audit_event"); err != nil || dir != "" {
		t.Errorf("empty root segment dir = %q, %v", dir, err)
	}
	if dir, err := GetStreamSegmentDir(root, ""); err != nil || dir != "" {
		t.Errorf("empty kind segment dir = %q, %v", dir, err)
	}
	kinds := StreamStorageEnabledKindsList()
	if len(kinds) > 0 {
		dir, err := GetStreamSegmentDir(root, kinds[0])
		if err != nil {
			t.Errorf("stream segment dir for %s: %v", kinds[0], err)
		} else if !strings.HasSuffix(filepath.ToSlash(dir), "/"+kinds[0]) {
			t.Errorf("stream segment dir = %q", dir)
		}
	}
}

func mediumPathWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
}

func waitPathRefresh(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err, ok := <-done:
		if !ok {
			t.Fatal("refresh channel closed without a result")
		}
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("path cache refresh did not finish")
		return nil
	}
}

func TestPathCacheCoverage_RefreshCompletesAndHonorsCancellation(t *testing.T) {
	if err := waitPathRefresh(t, RefreshPathCacheForProject(context.Background(), "", nil, nil)); err != nil {
		t.Errorf("empty project refresh = %v", err)
	}

	root := t.TempDir()
	var completed atomic.Int32
	var completeErr atomic.Value
	opts := &PathCacheRefreshOptions{
		HeartbeatInterval: 10 * time.Millisecond,
		OnHeartbeat:       func(string) {},
		OnComplete: func(err error) {
			completed.Add(1)
			if err != nil {
				completeErr.Store(err.Error())
			}
		},
	}
	var nilCtx context.Context
	if err := waitPathRefresh(t, RefreshPathCacheForProject(nilCtx, root, nil, opts)); err != nil {
		t.Fatalf("refresh = %v", err)
	}
	if completed.Load() != 1 {
		t.Errorf("completion callback called %d times", completed.Load())
	}
	if v := completeErr.Load(); v != nil {
		t.Errorf("completion error = %v", v)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelledCallback atomic.Bool
	err := waitPathRefresh(t, RefreshPathCacheForProject(ctx, root, nil, &PathCacheRefreshOptions{
		OnComplete: func(err error) {
			if errors.Is(err, context.Canceled) {
				cancelledCallback.Store(true)
			}
		},
	}))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled refresh error = %v, want context.Canceled", err)
	}
	if !cancelledCallback.Load() {
		t.Error("cancelled refresh did not report cancellation to OnComplete")
	}

	fs, storageRoot := discoveryCoverageStorage(t)
	if err := waitPathRefresh(t, RefreshPathCacheForProject(context.Background(), storageRoot, fs, nil)); err != nil {
		t.Errorf("refresh with storage provider = %v", err)
	}
	RefreshPathCacheForProjectAsync(root, nil)
}
