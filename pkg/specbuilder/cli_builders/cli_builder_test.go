package cli_builders

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/testenvroot"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCLIBuilder_WrapsZQK(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping slow go run in short mode")
	}
	// Execute the equivalent of `./bin/zqk object list policy`
	// Note: since this is run in the package dir, we reference the zqk binary relatively
	// or we can use "go run ../../../cmd/zqk"

	spec := CLISpec{
		Name:    "go_run_zqk",
		Command: "go",
		Timeout: 60 * time.Second,
	}

	testRoot := t.TempDir()
	if err := testenvroot.BootstrapRoot(testRoot, "../../../"); err != nil {
		t.Fatalf("BootstrapRoot: %v", err)
	}
	builder := NewCLIBuilder(spec, nil).
		WithEnv(testkit.SubprocessEnvWithHarnessKey(testRoot,
			"ZQK_SESSION_ID=",
			"ZQK_CONVERGENCE_SESSION_ID=",
		)).
		WithArgs("run", "../../../cmd/zqk", "object", "list", "policy", "--limit", "1")

	if _, err := fileutil.Stat("../../../cmd/zqk"); err != nil {
		t.Fatalf("expected ../../../cmd/zqk to exist in repository tree: %v", err)
	}

	output, err := builder.Execute(context.Background())
	if err != nil {
		t.Fatalf("Failed to execute zqk via CLIBuilder: %v", err)
	}

	outStr := string(output)
	if !strings.Contains(outStr, "ID") && !strings.Contains(outStr, "Kind") && !strings.Contains(outStr, "policy") {
		t.Logf("Output: %s", outStr)
		t.Errorf("Expected 'ID', 'Kind', or 'policy' in output indicating a successful list operation")
	}

	t.Logf("CLIBuilder successfully executed ZQK and captured output:\n%s", outStr)
}
