package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func plan361G03ResetGlobals() {
	objects.GetGlobalLifecycleLoader().ClearCache()
	objects.ResetGlobalFieldRegistryForTesting()
	objects.ResetGlobalKindMappingsConfig()
	objects.ResetGlobalKindMapperForTesting()
	GetGlobalObjectIDCache().Clear()
}

func plan361G03Isolate(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if err := coordination.DrainGlobalCoordinator(5 * time.Second); err != nil {
			t.Errorf("drain coordinator: %v", err)
		}
		plan361G03ResetGlobals()
	})
}

func plan361G03JoinRoot(t *testing.T, root string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := WaitProjectCacheBackgroundWork(ctx, root); err != nil {
		t.Fatalf("WaitProjectCacheBackgroundWork(%s): %v", root, err)
	}
	if err := coordination.DrainGlobalCoordinator(5 * time.Second); err != nil {
		t.Fatalf("DrainGlobalCoordinator: %v", err)
	}
}

func plan361G03WriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func plan361G03WriteSeats(t *testing.T, root string, seats []AgentSeatBinding) {
	t.Helper()
	path := agentSeatsStatePath(root)
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir seats dir: %v", err)
	}
	data, err := json.Marshal(AgentSeatsState{UpdatedAt: "2026-12-28T00:00:00Z", Seats: seats})
	if err != nil {
		t.Fatalf("marshal seats: %v", err)
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm600); err != nil {
		t.Fatalf("write seats: %v", err)
	}
}

func plan361G03KindFile(t *testing.T, root, kind, name, content string) string {
	t.Helper()
	dir := getKindDirectory(root, kind)
	if dir == "" {
		t.Fatalf("no directory for kind %s", kind)
	}
	path := filepath.Join(dir, name)
	plan361G03WriteFile(t, path, content)
	return path
}

func plan361G03ProcessDir(t *testing.T, root string) string {
	t.Helper()
	dir := datacell.ProcessPrimaryDir(root)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir process dir: %v", err)
	}
	return dir
}

func plan361G03Wave2Root(t *testing.T) string {
	t.Helper()
	plan361G03Isolate(t)
	root := newSystemWave2TempRoot(t)
	plan361G03ProcessDir(t, root)
	return root
}

func plan361G03IdentityFixture(t *testing.T) (string, *memIdentityStorage) {
	t.Helper()
	plan361G03Isolate(t)
	return t.TempDir(), newMemIdentityStorage()
}

func plan361G03BindCheckCmd(t *testing.T, root string, cmd *cobra.Command) *cli.Context {
	t.Helper()
	cmd.SetContext(context.Background())
	cliCtx := cli.ContextForProjectRoot(root)
	cli.SetContext(cmd, cliCtx)
	return cliCtx
}

func plan361G03BufferedCmd(t *testing.T, root string, cmd *cobra.Command) (*cobra.Command, *cli.Context) {
	t.Helper()
	var out bytes.Buffer
	cmd.SetOut(&out)
	return cmd, plan361G03BindCheckCmd(t, root, cmd)
}

func plan361G03BindObjectIDCache(t *testing.T, root string) *ObjectIDCache {
	t.Helper()
	cache := GetGlobalObjectIDCache()
	cache.Clear()
	t.Cleanup(func() { cache.Clear() })
	cache.SetMetadata(&ObjectIDCacheMetadata{
		ProjectRoot: root,
		ProcessDir:  plan361G03ProcessDir(t, root),
	})
	return cache
}
