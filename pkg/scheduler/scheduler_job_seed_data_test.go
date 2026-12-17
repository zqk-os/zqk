package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestSchedulerJobSeedDataConformance validates that all scheduler_job seed
// data objects conform to their object specifications.
// It addresses core-backlog by running 'zqk system check scheduler_job'.
func TestSchedulerJobSeedDataConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping seed data conformance test in short mode")
	}

	cwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("failed to get working directory: %v", err)
	}

	projectRoot := filepath.Join(cwd, "..", "..")
	if _, err := fileutil.Stat(filepath.Join(projectRoot, "go.mod")); fileutil.IsNotExist(err) {
		t.Fatalf("could not find project root at %s", projectRoot)
	}

	ctx := context.Background()

	// Use the pre-compiled CLI binary to avoid IsInTest() returning true via 'go-build' heuristics.
	// We skip the test if it's not present, rather than blocking on compilation,
	// which causes extreme timeouts when multiple test bundles run concurrently.
	binPath := filepath.Join(projectRoot, "bin", "zqk")
	if _, err := fileutil.Stat(binPath); os.IsNotExist(err) {
		t.Skipf("compiled CLI binary not found at %s (build bin/zqk first)", binPath)
	}

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "scheduler_job_seed_data",
		SeedSchemaPlane: true,
		SkipFileStorage: true,
	})

	cmd := testkit.ManagedCommand(t, ctx, binPath, "system", "check", "scheduler_job", "--format", "json", "--ignore-scheduler-down", "--allow-degraded") //nolint:gosec
	cmd.Dir = proj.Root
	cmd.Env = testkit.SubprocessEnvWithHarnessKey(proj.Root, zqkenv.DevCodegen().Name()+"=1")

	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scheduler_job seed data validation failed: %v\nOutput: %s", err, string(output))
	}

	outStr := string(output)
	if strings.Contains(outStr, `"level":"error"`) {
		t.Fatalf("scheduler_job seed data validation logged an error:\n%s", outStr)
	}
}
