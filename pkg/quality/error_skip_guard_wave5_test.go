package quality

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var wave5SkipGuardPackages = []string{
	"cmd/zqk/app",
	"cmd/zqk/ci",
	"cmd/zqk/feed",
	"cmd/zqk/keystore",
	"cmd/zqk/mcp",
	"cmd/zqk/organizational",
	"cmd/zqk/swarm",
	"cmd/zqk/system",
	"cmd/zqk/ui",
	"cmd/zqk/utility",
	"pkg/adapters/cursor",
	"pkg/agentprompt",
	"pkg/cef",
	"pkg/cli",
	"pkg/cli/bldr_cli_cmd_v1",
	"pkg/config",
	"pkg/datacellregistry",
	"pkg/filter",
	"pkg/gantt",
	"pkg/graph/memgraph",
	"pkg/localci",
	"pkg/mcp",
	"pkg/mcp/testing",
	"pkg/mesh",
	"pkg/migration/detector",
	"pkg/operational",
	"pkg/osslaunch",
	"pkg/pm",
	"pkg/processhygiene",
	"pkg/resourcehygiene",
	"pkg/scenario",
	"pkg/specbuilder",
	"pkg/specbuilder/cli_builders",
	"pkg/specorigination",
	"pkg/storage/wal",
	"pkg/supply",
	"pkg/swarm",
	"pkg/testenvroot",
	"pkg/testservices",
	"pkg/walutil",
	"pkg/workflow/whatsnext",
}

// TestErrorConditionedSkips_Wave5 enforces the F-TST-008 Wave 5 Final fail-closed static floor
// across all 41 remaining Wave 5 packages (zero error-conditioned t.Skip/t.Skipf/t.SkipNow calls)
// and verifies the negative adversarial boundary on synthetic test fixtures.
func TestErrorConditionedSkips_Wave5(t *testing.T) {
	t.Parallel()
	t.Run("static_floor_zero_error_conditioned_skips", assertWave5ErrorSkipStaticFloor)
	t.Run("negative_boundary_rejects_synthetic_error_skips", assertWave5RejectsSyntheticErrorSkips)
	t.Run("allows_upfront_capability_and_mode_gates", assertWave5AllowsCapabilityGates)
}

func assertWave5ErrorSkipStaticFloor(t *testing.T) {
	t.Parallel()
	root := qualityRepoRoot(t)
	if _, err := fileutil.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root missing go.mod at %s: %v", root, err)
	}

	var violations []errorConditionedSkipViolation
	for _, pkgRel := range wave5SkipGuardPackages {
		pkgDir := filepath.Join(root, pkgRel)
		if _, err := fileutil.Stat(pkgDir); err != nil {
			t.Fatalf("Wave 5 package dir missing at %s: %v", pkgDir, err)
		}
		pkgViolations, err := scanErrorConditionedSkipsInPackageDir(pkgDir)
		if err != nil {
			t.Fatalf("scan %s: %v", pkgRel, err)
		}
		for _, v := range pkgViolations {
			if rel, relErr := filepath.Rel(root, v.File); relErr == nil {
				v.File = rel
			}
			violations = append(violations, v)
		}
	}

	if len(violations) > 0 {
		var b strings.Builder
		b.WriteString("error-conditioned t.Skip calls detected in Wave 5 packages (0 allowed):\n")
		for _, v := range violations {
			b.WriteString("  - ")
			b.WriteString(v.String())
			b.WriteByte('\n')
		}
		t.Fatal(b.String())
	}
}

func assertWave5RejectsSyntheticErrorSkips(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	badSrc := `package synthetic

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBadWave5Skips(t *testing.T) {
	if _, err := os.Stat("missing"); err != nil {
		t.Skip("masked stat error")
	}
	if _, err := net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Skipf("masked tcp listen error: %v", err)
	}
	var moveErr error
	if moveErr != nil {
		if strings.Contains(moveErr.Error(), "pattern") {
			t.Skipf("masked nested error: %v", moveErr)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("masked lookpath error")
	}
}
`
	badPath := filepath.Join(dir, "bad_wave5_skip_test.go")
	if err := fileutil.WriteSecureFile(badPath, []byte(badSrc)); err != nil {
		t.Fatalf("write bad fixture: %v", err)
	}
	violations, err := scanErrorConditionedSkipsInPackageDir(dir)
	if err != nil {
		t.Fatalf("scan bad fixture: %v", err)
	}
	if len(violations) != 4 {
		t.Fatalf("expected 4 error-conditioned skip violations, got %d: %v", len(violations), violations)
	}
}

func assertWave5AllowsCapabilityGates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	goodSrc := `package synthetic

import (
	"os"
	"runtime"
	"testing"
)

func hasOptionalRsvg() bool { return false }

func TestGoodWave5CapabilityGates(t *testing.T) {
	if testing.Short() {
		t.Skip("skip slow test in -short mode")
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0000 requires non-root POSIX environment")
	}
	if !hasOptionalRsvg() {
		t.Skip("rsvg-convert not on PATH")
	}
}
`
	goodPath := filepath.Join(dir, "good_wave5_gate_test.go")
	if err := fileutil.WriteSecureFile(goodPath, []byte(goodSrc)); err != nil {
		t.Fatalf("write good fixture: %v", err)
	}
	violations, err := scanErrorConditionedSkipsInPackageDir(dir)
	if err != nil {
		t.Fatalf("scan good fixture: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations for legitimate capability gates, got %d: %v", len(violations), violations)
	}
}
