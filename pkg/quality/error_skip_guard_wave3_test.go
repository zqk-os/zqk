package quality

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var wave3SkipGuardPackages = []string{
	"pkg/storage",
	"pkg/storage/cas",
	"cmd/zqk/object",
	"cmd/zqk/automation",
	"pkg/zqkcli",
	"pkg/zqktime",
}

func scanErrorConditionedSkipsInPackageDir(dir string) ([]errorConditionedSkipViolation, error) {
	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var all []errorConditionedSkipViolation
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		v, err := scanErrorConditionedSkipsInFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		all = append(all, v...)
	}
	return all, nil
}

// TestErrorConditionedSkips_Wave3 enforces the F-TST-008 Wave 3 fail-closed static floor
// across all 6 Wave 3 packages (zero error-conditioned t.Skip/t.Skipf/t.SkipNow calls)
// and verifies the negative adversarial boundary on synthetic test fixtures.
func TestErrorConditionedSkips_Wave3(t *testing.T) {
	t.Parallel()
	t.Run("static_floor_zero_error_conditioned_skips", assertWave3ErrorSkipStaticFloor)
	t.Run("negative_boundary_rejects_synthetic_error_skips", assertWave3RejectsSyntheticErrorSkips)
	t.Run("allows_upfront_capability_and_mode_gates", assertWave3AllowsCapabilityGates)
}

func assertWave3ErrorSkipStaticFloor(t *testing.T) {
	t.Parallel()
	root := qualityRepoRoot(t)
	if _, err := fileutil.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root missing go.mod at %s: %v", root, err)
	}

	var violations []errorConditionedSkipViolation
	for _, pkgRel := range wave3SkipGuardPackages {
		pkgDir := filepath.Join(root, pkgRel)
		if _, err := fileutil.Stat(pkgDir); err != nil {
			t.Fatalf("Wave 3 package dir missing at %s: %v", pkgDir, err)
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
		b.WriteString("error-conditioned t.Skip calls detected in Wave 3 packages (0 allowed):\n")
		for _, v := range violations {
			b.WriteString("  - ")
			b.WriteString(v.String())
			b.WriteByte('\n')
		}
		t.Fatal(b.String())
	}
}

func assertWave3RejectsSyntheticErrorSkips(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	badSrc := `package synthetic

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBadWave3Skips(t *testing.T) {
	if _, err := os.Stat("missing"); err != nil {
		t.Skip("masked stat error")
	}
	if _, err := os.Stat("missing"); os.IsNotExist(err) {
		t.Skipf("masked not-exist: %v", err)
	}
	var createErr error
	if createErr != nil {
		if strings.Contains(createErr.Error(), "timeout") {
			t.Skipf("masked nested error: %v", createErr)
		}
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("masked lookpath error")
	}
}
`
	badPath := filepath.Join(dir, "bad_wave3_skip_test.go")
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

func assertWave3AllowsCapabilityGates(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	goodSrc := `package synthetic

import (
	"runtime"
	"testing"
)

func hasOptionalPython() bool { return false }

func TestGoodWave3CapabilityGates(t *testing.T) {
	if testing.Short() {
		t.Skip("skip slow test in -short mode")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only visibility check")
	}
	if !hasOptionalPython() {
		t.Skip("python3 not on PATH")
	}
}
`
	goodPath := filepath.Join(dir, "good_wave3_gate_test.go")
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
