package healthchk

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/healthcheck"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type errOutputWriter struct {
	err error
}

func (w errOutputWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type stubHealthRegistry struct {
	monitors []healthcheck.Monitor
	runRes   *healthcheck.Result
	runErr   error
}

func (s *stubHealthRegistry) Register(m healthcheck.Monitor) {
	s.monitors = append(s.monitors, m)
}

func (s *stubHealthRegistry) List() []healthcheck.Monitor {
	return s.monitors
}

func (s *stubHealthRegistry) Get(id string) (healthcheck.Monitor, bool) {
	for _, m := range s.monitors {
		if m.ID() == id {
			return m, true
		}
	}
	return nil, false
}

func (s *stubHealthRegistry) IsEnabled(_ string) bool {
	return true
}

func (s *stubHealthRegistry) SetEnabled(_ string, _ bool) error {
	return nil
}

func (s *stubHealthRegistry) Run(_ context.Context, _ string, _ string) (*healthcheck.Result, error) {
	return s.runRes, s.runErr
}

func newBareCmdWithProjectRoot(t *testing.T, projectRoot string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	cctx := cli.ContextForProjectRoot(projectRoot)
	cli.SetContext(cmd, cctx)
	return cmd
}

func writeCorruptMonitorConfig(t *testing.T, projectRoot string) {
	t.Helper()
	cfgPath := paths.AgentRuntimeFile(projectRoot, "health_monitors.json")
	if err := fileutil.EnsureDir(filepath.Dir(cfgPath)); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("{corrupt-json"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
}

func enterEmptyWorkspace(t *testing.T) string {
	t.Helper()
	emptyDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")
	t.Chdir(emptyDir)
	return emptyDir
}

func swapDefaultRegistry(t *testing.T, replacement healthcheck.Registry) healthcheck.Registry {
	t.Helper()
	orig := healthcheck.DefaultRegistry
	t.Cleanup(func() { healthcheck.DefaultRegistry = orig })
	healthcheck.DefaultRegistry = replacement
	return orig
}

func executeHealthchkWithRoot(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	cmd, buf := createHealthchkTestCmd(t, root, nil, args...)
	err := cmd.Execute()
	return buf.String(), err
}

func TestHealthchkCoverageElevation_ResolveBoundRegistryErrors(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// 1. Non-DefaultRegistryImpl returns unsupported persistence error.
	orig := swapDefaultRegistry(t, &stubHealthRegistry{})
	cmd := newBareCmdWithProjectRoot(t, root)
	if _, _, err := resolveBoundRegistry(cmd); err == nil || !strings.Contains(err.Error(), "does not support config persistence") {
		t.Fatalf("expected unsupported persistence error, got %v", err)
	}

	// 2. Corrupt health_monitors.json fails BindProjectRoot.
	healthcheck.DefaultRegistry = orig
	writeCorruptMonitorConfig(t, root)
	if _, _, err := resolveBoundRegistry(cmd); err == nil {
		t.Fatal("expected BindProjectRoot error on corrupt health_monitors.json")
	}
}

func TestHealthchkCoverageElevation_ListFallbackAndBindError(t *testing.T) {
	// 1. No project root falls back to empty projectRoot without failing list.
	enterEmptyWorkspace(t)

	cmdNoRoot := NewHealthchkCmd()
	var buf bytes.Buffer
	cmdNoRoot.SetOut(&buf)
	cmdNoRoot.SetErr(&buf)
	cmdNoRoot.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cctx := cli.ContextForProjectRoot("")
	cctx.ProjectRoot = ""
	cli.SetContext(cmdNoRoot, cctx)
	cmdNoRoot.SetArgs([]string{"list"})
	if err := cmdNoRoot.Execute(); err != nil {
		t.Fatalf("healthchk list without project root failed: %v", err)
	}

	// 2. Corrupt config logs debug error on BindProjectRoot and still lists monitors.
	corruptRoot := t.TempDir()
	writeCorruptMonitorConfig(t, corruptRoot)
	t.Setenv("ZQK_PROJECT_ROOT", corruptRoot)

	outCorrupt, err := executeHealthchkWithRoot(t, corruptRoot, "list")
	if err != nil {
		t.Fatalf("healthchk list with corrupt config failed: %v", err)
	}
	if !strings.Contains(outCorrupt, "object_volume") {
		t.Fatalf("expected monitor list output, got %q", outCorrupt)
	}
}

func TestHealthchkCoverageElevation_UpdateAndBulkDisableErrorBranches(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// 1. runUpdate missing --enabled flag returns flag read error.
	bareUpdate := newBareCmdWithProjectRoot(t, root)
	if err := runUpdate(bareUpdate, []string{"object_volume"}); err == nil || !strings.Contains(err.Error(), "read --enabled flag") {
		t.Fatalf("expected --enabled flag error, got %v", err)
	}

	// 2. runBulkDisable missing --ids/--ids-file flags returns flag bag error.
	bareBulk := newBareCmdWithProjectRoot(t, root)
	if err := runBulkDisable(bareBulk, nil); err == nil {
		t.Fatal("expected runBulkDisable flag error on bare command")
	}

	// 3. runBulkDisable logs warning and continues when SetEnabled fails for unknown monitor.
	outBulk, err := executeHealthchkWithRoot(t, root, "bulk", "disable", "--ids", "unknown_monitor_xyz")
	if err != nil {
		t.Fatalf("bulk disable unknown monitor should warn and succeed, got %v", err)
	}
	if !strings.Contains(outBulk, "Disabled 1 monitor(s)") {
		t.Fatalf("expected disabled count output, got %q", outBulk)
	}

	// 4. resolveBoundRegistry error propagates in both runUpdate and runBulkDisable.
	writeCorruptMonitorConfig(t, root)
	if _, err := executeHealthchkWithRoot(t, root, "update", "object_volume", "--enabled=false"); err == nil {
		t.Fatal("expected runUpdate error when BindProjectRoot fails")
	}
	if _, err := executeHealthchkWithRoot(t, root, "bulk", "disable", "--ids", "object_volume"); err == nil {
		t.Fatal("expected runBulkDisable error when BindProjectRoot fails")
	}
}

func TestHealthchkCoverageElevation_RunValidationAndOutputErrors(t *testing.T) {
	// 1. Missing project root returns error from runRun.
	enterEmptyWorkspace(t)

	noRootCmd := newRunCmd()
	cctxNoRoot := cli.ContextForProjectRoot("")
	cctxNoRoot.ProjectRoot = ""
	cli.SetContext(noRootCmd, cctxNoRoot)
	if err := runRun(noRootCmd, nil); err == nil || !strings.Contains(err.Error(), "project root not found") {
		t.Fatalf("expected project root not found error, got %v", err)
	}

	// 2. Bare command missing --format flag returns flag error; nil cmd.Context defaults to Background.
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	bareRun := newBareCmdWithProjectRoot(t, root)
	if err := runRun(bareRun, nil); err == nil || !strings.Contains(err.Error(), "read --format flag") {
		t.Fatalf("expected --format flag error, got %v", err)
	}

	// 3. Unsupported --format returns validation error.
	if _, err := executeHealthchkWithRoot(t, root, "run", "object_volume", "--format", "xml"); err == nil || !strings.Contains(err.Error(), "unsupported --format") {
		t.Fatalf("expected unsupported format error, got %v", err)
	}

	// 4. Corrupt config logs debug BindProjectRoot error and continues executing run.
	writeCorruptMonitorConfig(t, root)
	outCorrupt, err := executeHealthchkWithRoot(t, root, "run", "object_volume")
	if err != nil {
		t.Fatalf("run with corrupt config should continue after debug log, got %v", err)
	}
	if !strings.Contains(outCorrupt, "status=") {
		t.Fatalf("expected status= output, got %q", outCorrupt)
	}
}

func TestHealthchkCoverageElevation_RunWriteErrorsAndFailStatus(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", root)
	swapDefaultRegistry(t, &stubHealthRegistry{
		runRes: &healthcheck.Result{Status: "ok", Summary: "all good"},
	})

	// 1. Writer errors across json, yaml, and table output formats.
	boom := errors.New("simulated output write error")
	for _, format := range []string{"json", "yaml", "table"} {
		cmd := NewHealthchkCmd()
		cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), errOutputWriter{err: boom}))
		cli.SetContext(cmd, cli.ContextForProjectRoot(root))
		cmd.SetArgs([]string{"run", "--format", format})
		if err := cmd.Execute(); err == nil {
			t.Errorf("format=%s: expected output writer error, got nil", format)
		}
	}

	// 2. Result status == "fail" returns health check failed error after writing output.
	healthcheck.DefaultRegistry = &stubHealthRegistry{
		runRes: &healthcheck.Result{Status: "fail", Summary: "disk threshold exceeded"},
	}
	outFail, err := executeHealthchkWithRoot(t, root, "run", "--format", "table")
	if err == nil || !strings.Contains(err.Error(), "health check failed: disk threshold exceeded") {
		t.Fatalf("expected health check failed error, got %v", err)
	}
	if !strings.Contains(outFail, "status=fail") {
		t.Fatalf("expected status=fail in output before error, got %q", outFail)
	}
}
