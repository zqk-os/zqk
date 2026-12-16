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

	var prevUpdated time.Time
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

		data, err := fileutil.ReadFile(metricsPath)
		if err != nil {
			t.Fatalf("run %d: expected %s to exist after CLI exit: %v", i, metricsPath, err)
		}

		var payload struct {
			Metrics map[string]*clitool.CommandMetrics `json:"metrics"`
			Updated time.Time                          `json:"updated"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatalf("run %d: command_metrics.json invalid JSON: %v\nraw:\n%s", i, err, string(data))
		}
		if payload.Updated.IsZero() {
			t.Fatalf("run %d: expected non-zero updated timestamp", i)
		}
		if !prevUpdated.IsZero() && !payload.Updated.After(prevUpdated) {
			t.Fatalf("run %d: expected updated timestamp %v to advance past %v", i, payload.Updated, prevUpdated)
		}
		prevUpdated = payload.Updated

		var totalInvocations int
		for _, m := range payload.Metrics {
			totalInvocations += m.InvocationCount
		}
		if totalInvocations != i {
			t.Fatalf("run %d: expected total invocation_count=%d, got %d (metrics=%+v)", i, i, totalInvocations, payload.Metrics)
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
}
