package storage

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const cov85ScenarioName = "cov85-scenario"

// chdirCov85ScenarioModule makes a throwaway Go module holding test-scenarios/<name> the
// current module (go env GOMOD resolves from the working directory) and returns the
// original working directory so callers can switch back to the real module root.
func chdirCov85ScenarioModule(t *testing.T, withScenario bool) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	modRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(modRoot, "go.mod"), []byte("module example.com/cov85scenario\n\ngo 1.26\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if withScenario {
		goal := filepath.Join(modRoot, "test-scenarios", cov85ScenarioName, "goals", "GOAL-cov85.yaml")
		if err := fileutil.MkdirAll(filepath.Dir(goal), paths.DirPerm755); err != nil {
			t.Fatalf("mkdir scenario: %v", err)
		}
		if err := fileutil.WriteFile(goal, []byte("id: GOAL-cov85\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write scenario object: %v", err)
		}
	}
	t.Chdir(modRoot)
	return wd
}

func TestSetupScenarioTestEnvironmentForTest_CopiesScenarioIntoIsolatedRoot(t *testing.T) {
	chdirCov85ScenarioModule(t, true)

	env := SetupScenarioTestEnvironmentForTest(t, cov85ScenarioName)

	if env.ScenarioName != cov85ScenarioName || env.ScenarioRoot != filepath.Join(env.TestRoot, cov85ScenarioName) {
		t.Fatalf("unexpected scenario env: %+v", env)
	}
	got, err := fileutil.ReadFile(filepath.Join(env.ScenarioRoot, "goals", "GOAL-cov85.yaml"))
	if err != nil || string(got) != "id: GOAL-cov85\n" {
		t.Fatalf("scenario object not copied: %q, %v", got, err)
	}
	if root := os.Getenv(zqkenv.TestRoot().Name()); root != env.ScenarioRoot {
		t.Fatalf("%s = %q, want %q", zqkenv.TestRoot().Name(), root, env.ScenarioRoot)
	}
}

func TestSetupScenarioTestEnvironmentForTest_SkipsWhenScenarioMissing(t *testing.T) {
	chdirCov85ScenarioModule(t, false)

	var sub *testing.T
	t.Run("missing", func(t *testing.T) {
		sub = t
		SetupScenarioTestEnvironmentForTest(t, cov85ScenarioName)
		t.Error("setup must stop the test when the scenario directory is absent")
	})
	if sub == nil || !sub.Skipped() {
		t.Fatal("missing scenario directory must skip, not fail or continue")
	}
}

func TestRunIsolatedCLICommand_ScopesSubprocessToScenarioRoot(t *testing.T) {
	scenarioDir := t.TempDir()

	cmd := RunIsolatedCLICommand("/bin/echo", []string{"object", "list"}, scenarioDir)

	if cmd.Dir != scenarioDir {
		t.Fatalf("cmd.Dir = %q, want %q", cmd.Dir, scenarioDir)
	}
	if !slices.Equal(cmd.Args, []string{"/bin/echo", "object", "list"}) {
		t.Fatalf("cmd.Args = %v", cmd.Args)
	}
	want := zqkenv.TestRoot().Name() + "=" + scenarioDir
	if !slices.Contains(cmd.Env, want) {
		t.Fatalf("subprocess env missing %q", want)
	}
}

func TestMustBootstrapScenarioRootForCLIForTest_SeedsSpecsFromModule(t *testing.T) {
	wd := chdirCov85ScenarioModule(t, true)
	env := SetupScenarioTestEnvironmentForTest(t, cov85ScenarioName)
	t.Chdir(wd)

	MustBootstrapScenarioRootForCLIForTest(t, env.ScenarioRoot)

	specs := filepath.Join(env.ScenarioRoot, paths.ProcessInternalObjectSpecsDir)
	if st, err := fileutil.Stat(specs); err != nil || !st.IsDir() {
		t.Fatalf("object specs not bootstrapped at %s: %v", specs, err)
	}
}
