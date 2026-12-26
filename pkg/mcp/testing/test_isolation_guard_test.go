package testing

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	stdtesting "testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const testingNestedDataDirLeakMsg = "FAIL: pkg/mcp/testing tests created nested %s directory in package dir; isolate ProjectRoot via SetCliInitializationContext(t.TempDir())"

func TestMain(m *stdtesting.M) {
	hadNestedDataDir := fileutil.Exists(paths.ProjectDataDir)
	exitCode := m.Run()
	if exitCode == 0 {
		if leakErr := checkNestedProjectDataDirLeak(hadNestedDataDir, fileutil.Exists(paths.ProjectDataDir)); leakErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("nested project data dir leak detected", leakErr).Log()
			os.Exit(1)
		}
	}
	os.Exit(exitCode)
}

func checkNestedProjectDataDirLeak(hadBefore, existsAfter bool) error {
	if !hadBefore && existsAfter {
		return fmt.Errorf(testingNestedDataDirLeakMsg, paths.ProjectDataDir)
	}
	return nil
}

func newIsolatedTestServer(t *stdtesting.T) *mcp.Server {
	t.Helper()
	return newIsolatedTestServerWithRoot(t, t.TempDir())
}

func newIsolatedTestServerWithRoot(t *stdtesting.T, projectRoot string) *mcp.Server {
	t.Helper()
	server := mcp.NewServer()
	server.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: projectRoot})
	return server
}

func TestCheckNestedProjectDataDirLeak_FailClosed(t *stdtesting.T) {
	t.Parallel()

	cases := []struct {
		name        string
		hadBefore   bool
		existsAfter bool
		wantErr     bool
	}{
		{
			name:        "new nested data dir triggers fail-closed error",
			hadBefore:   false,
			existsAfter: true,
			wantErr:     true,
		},
		{
			name:        "clean package dir before and after passes",
			hadBefore:   false,
			existsAfter: false,
			wantErr:     false,
		},
		{
			name:        "pre-existing data dir does not trigger false positive",
			hadBefore:   true,
			existsAfter: true,
			wantErr:     false,
		},
		{
			name:        "cleaned up pre-existing data dir passes",
			hadBefore:   true,
			existsAfter: false,
			wantErr:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *stdtesting.T) {
			t.Parallel()
			err := checkNestedProjectDataDirLeak(tc.hadBefore, tc.existsAfter)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected fail-closed leak error for hadBefore=%v existsAfter=%v, got nil", tc.hadBefore, tc.existsAfter)
				}
				if !strings.Contains(err.Error(), paths.ProjectDataDir) || !strings.Contains(err.Error(), "SetCliInitializationContext") {
					t.Fatalf("expected actionable error mentioning %s and SetCliInitializationContext, got: %v", paths.ProjectDataDir, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for hadBefore=%v existsAfter=%v: %v", tc.hadBefore, tc.existsAfter, err)
			}
		})
	}
}

func TestHermeticServerIsolation_NoNestedDataDirInPackageCWD(t *stdtesting.T) {
	t.Parallel()

	cwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("resolve package cwd: %v", err)
	}

	isolatedRoot := t.TempDir()
	server := newIsolatedTestServerWithRoot(t, isolatedRoot)
	if got := server.GetProjectRoot(); got != isolatedRoot {
		t.Fatalf("expected server project root %q, got %q", isolatedRoot, got)
	}

	defaultServer := newIsolatedTestServer(t)
	defaultRoot := defaultServer.GetProjectRoot()
	if defaultRoot == "" || defaultRoot == cwd || strings.HasPrefix(defaultRoot, cwd+string(filepath.Separator)) {
		t.Fatalf("expected newIsolatedTestServer root outside package cwd %q, got %q", cwd, defaultRoot)
	}

	mcp.RegisterCommonTools(server)
	executor := NewScenarioExecutor(server)

	results, runErr := executor.RunScenario(&TestScenario{
		Name: "hermetic-isolation-regression",
		Tests: []TestStep{
			{
				Name: "echo-step",
				Tool: "test_echo",
				Args: map[string]any{"message": "hermetic"},
			},
			{
				Name: "missing-tool-step",
				Tool: "nonexistent_hermetic_tool",
			},
		},
	})
	if results == nil {
		t.Fatal("expected non-nil scenario results")
	}
	if runErr == nil {
		t.Fatal("expected error from nonexistent tool step")
	}

	if fileutil.Exists(paths.ProjectDataDir) {
		t.Fatalf("isolated scenario execution leaked nested %s directory into package cwd %q", paths.ProjectDataDir, cwd)
	}
}
