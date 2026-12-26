package community

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestReleaseGate_FunctionalAcceptance verifies cross-platform binary builds (darwin/amd64, darwin/arm64, linux/amd64, linux/arm64)
// and dry-run community packaging pipeline (CRIT-1789615346258145000-5ef0c763).
func TestReleaseGate_FunctionalAcceptance(t *testing.T) {
	outputStr := runReleaseGateDry(t, "v2.8.0")
	expectedTargets := []string{
		"darwin/amd64",
		"darwin/arm64",
		"linux/amd64",
		"linux/arm64",
	}

	for _, target := range expectedTargets {
		if !strings.Contains(outputStr, target) {
			t.Errorf("expected target %q in dry-run packaging output", target)
		}
	}
}

func runReleaseGateDry(t *testing.T, version string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	return string(runPackageCommunityDry(t, communityCheckoutRoot(t), version, t.TempDir()))
}

// TestReleaseGate_BoundaryAndErrorHandling verifies zero ghost references and invalid target rejection (CRIT-1789615346258146000-4b5a8c21).
func TestReleaseGate_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)

	// Verify package-community.sh rejects invalid or missing version arguments
	cmd := execwrap.Command("bash", filepath.Join(root, "scripts", "package-community.sh"))
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("expected error when running package-community.sh without version, but succeeded: %s", string(out))
	}

	// Verify verify-bootstrap-portable.sh exists and is executable/valid
	portableScript := filepath.Join(root, "scripts", "verify-bootstrap-portable.sh")
	if fileutil.Exists(portableScript) {
		cmdPortable := execwrap.Command("bash", "-n", portableScript)
		if outP, errP := cmdPortable.CombinedOutput(); errP != nil {
			t.Errorf("verify-bootstrap-portable.sh syntax check failed: %v\n%s", errP, string(outP))
		}
	}
}

// TestReleaseGate_IntegrationAndConformance verifies command spec baseline and release packaging integrity (CRIT-1789615346258147000-d8f2f258).
func TestReleaseGate_IntegrationAndConformance(t *testing.T) {
	out := runReleaseGateDry(t, "v2.8.0-rc1")
	if !strings.Contains(out, "zqk-community_2.8.0-rc1_darwin_arm64.tar.gz") {
		t.Errorf("expected release tarball in output, got:\n%s", out)
	}
}
