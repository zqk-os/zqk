package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const metricsFlushHelperEnv = "ZQK_METRICS_FLUSH_HELPER_PROCESS"

// TestMetricsFlushHelperProcess is invoked as a subprocess by
// TestCLI_ObjectCount_FlushesCommandMetricsWithNoTempArtifacts so app.Execute()
// runs inside a real short-lived OS process that exits immediately afterward.
func TestMetricsFlushHelperProcess(t *testing.T) {
	if os.Getenv(metricsFlushHelperEnv) != "1" {
		return
	}
	sepIdx := -1
	for i, arg := range os.Args {
		if arg == "--" {
			sepIdx = i
			break
		}
	}
	if sepIdx < 0 || sepIdx+1 >= len(os.Args) {
		t.Fatal("missing CLI args after --")
	}
	os.Args = append([]string{"zqk"}, os.Args[sepIdx+1:]...)
	app.Execute()
	os.Exit(0)
}

func TestCLI_ObjectCount_FlushesCommandMetricsWithNoTempArtifacts(t *testing.T) {
	home := isolateAppTestHostEnv(t)
	tmpDir := t.TempDir()
	projectRoot, err := setupAppTestEnvironmentRoot(tmpDir)
	if err != nil {
		t.Fatalf("setupAppTestEnvironmentRoot: %v", err)
	}
	t.Setenv(zqkenv.TestRoot().Name(), projectRoot)
	zqkenv.ApplyIsolatedStorageEnv(t.Setenv)
	if err := copySpecsToTestRootApp(projectRoot); err != nil {
		t.Fatalf("copySpecsToTestRootApp: %v", err)
	}
	processBase := paths.ResolvePathFromCacheOrConstant(projectRoot, "process", paths.ProcessDir)
	backlogDir := filepath.Join(processBase, objects.GetDirectoryFromKind(objects.KindBacklogItem))
	if err := fileutil.MkdirAll(backlogDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir backlog: %v", err)
	}

	metricsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir)
	metricsPath := filepath.Join(metricsDir, paths.CommandMetricsFile)

	var prevLastSeen time.Time
	for i := 1; i <= 3; i++ {
		cmd := testkit.ManagedCommand(t, context.Background(), os.Args[0], "-test.run=^TestMetricsFlushHelperProcess$", "--", "object", "count", "backlog_item")
		cmd.Dir = projectRoot
		cmd.Env = zqkenv.SubprocessEnvironWithTestRootAndExtras(
			projectRoot,
			metricsFlushHelperEnv+"=1",
			"HOME="+home,
			"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
			"ZQK_CONFIG_DIR=",
			"ZQK_PROJECT_ROOT=",
			"ZQK_SESSION_ID=",
			"ZQK_STORAGE_TYPE=",
			"ZQK_API_KEY=",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run %d: CLI subprocess failed: %v\noutput:\n%s", i, err, string(out))
		}

		store, err := clitool.NewFileMetricsStore(metricsPath)
		if err != nil {
			t.Fatalf("run %d: NewFileMetricsStore(%s) failed after CLI exit: %v", i, metricsPath, err)
		}
		allMetrics, err := store.GetAllMetrics()
		if err != nil {
			t.Fatalf("run %d: GetAllMetrics failed: %v", i, err)
		}

		var totalInvocations int
		var latestLastSeen time.Time
		for _, m := range allMetrics {
			totalInvocations += m.InvocationCount
			if m.LastSeen.After(latestLastSeen) {
				latestLastSeen = m.LastSeen
			}
		}
		if latestLastSeen.IsZero() {
			t.Fatalf("run %d: expected non-zero last_seen timestamp", i)
		}
		if !prevLastSeen.IsZero() && !latestLastSeen.After(prevLastSeen) {
			t.Fatalf("run %d: expected last_seen %v to advance past %v", i, latestLastSeen, prevLastSeen)
		}
		prevLastSeen = latestLastSeen

		if totalInvocations != i {
			t.Fatalf("run %d: expected total invocation_count=%d, got %d (metrics=%+v)", i, i, totalInvocations, allMetrics)
		}

		entries, err := fileutil.ReadDir(metricsDir)
		if err != nil {
			t.Fatalf("run %d: ReadDir(%s): %v", i, metricsDir, err)
		}
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".tmp") {
				t.Fatalf("run %d: unexpected temp artifact left behind in %s: %s", i, metricsDir, entry.Name())
			}
		}
	}

	// Verify explicit Save compacts deltas into valid command_metrics.json with all 3 invocations.
	store, err := clitool.NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("final NewFileMetricsStore(%s): %v", metricsPath, err)
	}
	if err := store.Save(); err != nil {
		t.Fatalf("final Save: %v", err)
	}
	data, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("expected compacted %s to exist after Save: %v", metricsPath, err)
	}
	var payload struct {
		Metrics map[string]*clitool.CommandMetrics `json:"metrics"`
		Updated time.Time                          `json:"updated"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("compacted command_metrics.json invalid JSON: %v\nraw:\n%s", err, string(data))
	}
	if payload.Updated.IsZero() {
		t.Fatal("expected non-zero updated timestamp in compacted command_metrics.json")
	}
	var compactedInvocations int
	for _, m := range payload.Metrics {
		compactedInvocations += m.InvocationCount
	}
	if compactedInvocations != 3 {
		t.Fatalf("expected compacted total invocation_count=3, got %d", compactedInvocations)
	}
}
