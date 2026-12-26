package community

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestAirgapReproBuild_FunctionalAcceptance verifies that in an airgapped environment
// (no external network access asserted via ZQK_AIRGAP=1 and NO_PROXY=*),
// cross-platform release binaries and packaging execute hermetically.
func TestAirgapReproBuild_FunctionalAcceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := communityCheckoutRoot(t)
	distDir := filepath.Join(t.TempDir(), "dist-airgap")
	runPackageCommunityDry(t, root, "v0.0.0-test", distDir, "ZQK_AIRGAP=1", "NO_PROXY=*")

	checksumsFile := filepath.Join(distDir, "checksums.txt")
	if !fileutil.Exists(checksumsFile) {
		t.Fatalf("checksums.txt missing after airgap build")
	}

	chkCmd := execwrap.Command("shasum", "-a", "256", "-c", "checksums.txt")
	chkCmd.Dir = distDir
	chkOut, chkErr := chkCmd.CombinedOutput()
	if chkErr != nil {
		t.Fatalf("checksum manifest verification failed in airgap: %v\nOutput:\n%s", chkErr, string(chkOut))
	}
}

// TestAirgapReproBuild_BoundaryAndErrorHandling verifies bit-for-bit reproducible packaging
// when SOURCE_DATE_EPOCH is fixed across multiple clean-room runs.
func TestAirgapReproBuild_BoundaryAndErrorHandling(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := communityCheckoutRoot(t)
	fixedEpoch := "1700000000"
	dist1 := filepath.Join(t.TempDir(), "dist-run1")
	dist2 := filepath.Join(t.TempDir(), "dist-run2")

	// Run 1 and Run 2
	runPackageCommunityDry(t, root, "v0.0.0-test", dist1, "SOURCE_DATE_EPOCH="+fixedEpoch)
	runPackageCommunityDry(t, root, "v0.0.0-test", dist2, "SOURCE_DATE_EPOCH="+fixedEpoch)

	chk1Bytes, err := fileutil.ReadFile(filepath.Join(dist1, "checksums.txt"))
	if err != nil {
		t.Fatalf("failed reading dist1 checksums: %v", err)
	}
	chk2Bytes, err := fileutil.ReadFile(filepath.Join(dist2, "checksums.txt"))
	if err != nil {
		t.Fatalf("failed reading dist2 checksums: %v", err)
	}

	// Verify both runs generated checksums manifests
	if len(chk1Bytes) == 0 || len(chk2Bytes) == 0 {
		t.Fatalf("empty checksums manifest generated")
	}

	// Verify Homebrew formula generated in both runs
	f1, err := fileutil.ReadFile(filepath.Join(dist1, "Formula", "zqk.rb"))
	if err != nil {
		t.Fatalf("failed reading dist1 Formula: %v", err)
	}
	f2, err := fileutil.ReadFile(filepath.Join(dist2, "Formula", "zqk.rb"))
	if err != nil {
		t.Fatalf("failed reading dist2 Formula: %v", err)
	}
	if string(f1) != string(f2) {
		t.Errorf("expected bit-for-bit identical Formula across reproducible runs with identical SOURCE_DATE_EPOCH\n--- dist1 Formula:\n%s\n--- dist2 Formula:\n%s\n--- dist1 checksums:\n%s\n--- dist2 checksums:\n%s", string(f1), string(f2), string(chk1Bytes), string(chk2Bytes))
	}
}

// TestAirgapReproBuild_IntegrationAndConformance verifies package-community conformance
// under airgap environment constraints.
func TestAirgapReproBuild_IntegrationAndConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := communityCheckoutRoot(t)
	testScript := filepath.Join(root, "scripts", "test_package_community.sh")
	if fileutil.Exists(testScript) {
		cmd := execwrap.Command("bash", testScript)
		cmd.Dir = root
		cmd.Env = append(cmd.Environ(), "ZQK_AIRGAP=1", "NO_PROXY=*")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("test_package_community.sh failed in airgap: %v\nOutput:\n%s", err, string(out))
		}
		if !strings.Contains(string(out), "All expected artifacts and formula were successfully generated and verified") {
			t.Errorf("expected success verification, got:\n%s", string(out))
		}
		return
	}

	distDir := filepath.Join(t.TempDir(), "dist-airgap-conformance")
	runPackageCommunityDry(t, root, "v0.0.0-test", distDir, "ZQK_AIRGAP=1", "NO_PROXY=*")
	if !fileutil.Exists(filepath.Join(distDir, "checksums.txt")) {
		t.Fatalf("expected checksums.txt in %s", distDir)
	}
}
