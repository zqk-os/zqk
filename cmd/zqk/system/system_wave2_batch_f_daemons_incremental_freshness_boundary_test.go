package system

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestWave2SystemBatchF_ShutdownEmergencyAmbientAndHostDaemons(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Chdir(root)

	if shutdownCmdLineMatchesProject("zqk object list", root) {
		t.Fatal("expected false for non-daemon cmdline")
	}
	if !shutdownCmdLineMatchesProject("zqk scheduler run --root "+root, root) {
		t.Fatal("expected true for matching scheduler cmdline")
	}
	sdCmd := NewShutdownCmd()
	if sdCmd == nil || sdCmd.Run == nil {
		t.Fatal("expected NewShutdownCmd with Run")
	}

	startCmd := NewStartCmd()
	if startCmd == nil || startCmd.Run == nil {
		t.Fatal("expected NewStartCmd with Run")
	}

	fakeBin := filepath.Join(root, "bin", "zqk")
	if err := fileutil.MkdirAll(filepath.Dir(fakeBin), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write fake bin/zqk: %v", err)
	}
	emCmd := NewEmergencyManagerCmd()
	bindWave2SystemCmd(emCmd, root, "table")
	if err := runEmergencyManager(emCmd, nil); err != nil {
		t.Fatalf("runEmergencyManager recovery path: %v", err)
	}

	ambCmd := NewAmbientDaemonCmd()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	ambCmd.SetContext(cancelCtx)
	if err := runAmbientDaemon(ambCmd, nil); err != nil {
		t.Fatalf("runAmbientDaemon cancelled: %v", err)
	}
	if !fileutil.Exists(filepath.Join(root, paths.ProjectDataDir, paths.AgentRuntimeDir, "ambient_context.json")) {
		t.Fatal("expected ambient_context.json written")
	}

	if productCLI(root) == "" {
		t.Fatal("expected non-empty productCLI")
	}
	logger := logging.GetLoggerFromProfile("system")
	units := defaultHostDaemons(root, logger)
	if len(units) != 2 {
		t.Fatalf("expected 2 host daemon units, got %d", len(units))
	}
	logHostDaemonReport(nil, "start", hostDaemonReport{})
	logHostDaemonReport(logger, "start", hostDaemonReport{
		Started: []string{"scheduler"},
		Skipped: []string{"ambient"},
		Stopped: []string{"scheduler"},
		Errors:  map[string]error{"ambient": errors.New("not running")},
	})
}

func TestWave2SystemBatchF_CacheFreshnessIncrementalAndServiceManager(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	RegisterCacheFreshnessHandler(PerformCacheFreshnessCheck)
	if n := PerformCacheFreshnessCheck("", "test", "op", nil); n != 0 {
		t.Fatalf("expected 0 for empty root, got %d", n)
	}
	kindDir := getKindDirectory(root, objects.KindGoal)
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir kindDir: %v", err)
	}
	liveFile := filepath.Join(kindDir, "GOAL-CF1.yaml")
	if err := fileutil.WriteFile(liveFile, []byte("id: GOAL-CF1\nkind: goal\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write liveFile: %v", err)
	}
	cache := GetGlobalObjectIDCache()
	cache.Clear()
	cache.Set("GOAL-CF1", &ObjectIDCacheEntry{ID: "GOAL-CF1", Kind: objects.KindGoal, FilePath: liveFile, MTime: time.Now().Add(-time.Hour)})
	cache.Set("GOAL-STALE", &ObjectIDCacheEntry{ID: "GOAL-STALE", Kind: objects.KindGoal, FilePath: filepath.Join(kindDir, "gone.yaml"), MTime: time.Now()})
	t.Cleanup(func() { cache.Clear() })
	if stale := PerformCacheFreshnessCheck(root, "unit", "test", []string{objects.KindGoal}); stale < 1 {
		t.Fatalf("expected >=1 stale entry cleaned, got %d", stale)
	}

	cmd := &cobra.Command{Use: "check"}
	bindWave2SystemCmd(cmd, root, "table")
	cliCtx := cli.ContextForProjectRoot(root)
	yp := parser.NewYAMLParser()
	val := validation.GetGlobalRegistry().Get("")
	resMap := map[string]*CheckResult{}
	validateSingleDirtyIncrementalFile(cmd, cliCtx, systemcheck.DirtyProcessFile{}, true, yp, val, cache, resMap)
	validateSingleDirtyIncrementalFile(cmd, cliCtx, systemcheck.DirtyProcessFile{Content: []byte(":::bad\n[")}, true, yp, val, cache, resMap)
	validateSingleDirtyIncrementalFile(cmd, cliCtx, systemcheck.DirtyProcessFile{
		Path:     "goal.yaml",
		FullPath: liveFile,
		Content:  []byte("id: GOAL-INC1\nkind: goal\ntitle: Inc\nstatus: originated\n"),
	}, false, yp, val, cache, resMap)
	if _, ok := resMap["GOAL-INC1"]; !ok {
		t.Fatal("expected GOAL-INC1 result in incremental map")
	}
	deduped := deduplicateIssues([]Issue{
		{Tier: 1, Category: "a", Message: "m"},
		{Tier: 1, Category: "a", Message: "m"},
		{Tier: 2, Category: "b", Message: "n"},
	})
	if len(deduped) != 2 {
		t.Fatalf("expected 2 deduped issues, got %d", len(deduped))
	}

	mockAdapter := service.NewMockAdapter("wave2-mock", true)
	if err := mockAdapter.Install(context.Background(), service.ServiceSpec{ID: "memgraph", DisplayName: "memgraph", Executable: "/bin/true"}); err != nil {
		t.Fatalf("mockAdapter.Install: %v", err)
	}
	sm := NewServiceManager(service.WithAdapter(mockAdapter))
	if err := sm.Start(context.Background(), "memgraph", &ServiceAuth{Username: "u", Password: "p"}); err != nil {
		t.Fatalf("ServiceManager.Start mock: %v", err)
	}
	if err := sm.Stop(context.Background(), "memgraph"); err != nil {
		t.Fatalf("ServiceManager.Stop mock: %v", err)
	}
	smNoHost := &ServiceManager{logger: logging.GetLoggerFromProfile("system")}
	if err := smNoHost.Start(context.Background(), "unknown-svc", nil); err == nil {
		t.Fatal("expected unknown service start error")
	}
	if err := smNoHost.Stop(context.Background(), "unknown-svc"); err == nil {
		t.Fatal("expected unknown service stop error")
	}
	if !strings.Contains(strings.ToLower("memgraph"), "memgraph") {
		t.Fatal("unreachable sanity guard")
	}
}
