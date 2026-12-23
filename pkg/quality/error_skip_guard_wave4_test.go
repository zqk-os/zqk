package quality

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var wave4SkipGuardPackages = []string{
	"pkg/community",
	"pkg/scheduler",
	"pkg/validation",
	"pkg/coordination",
	"pkg/objects",
	"pkg/metrics",
	"pkg/releasegate",
}

// TestErrorConditionedSkips_Wave4 enforces the F-TST-008 Wave 4 static floor across all 7 core
// packages (zero error-conditioned t.Skip/t.Skipf/t.SkipNow calls) and verifies the negative
// adversarial boundary against synthetic error-conditioned skips.
func TestErrorConditionedSkips_Wave4(t *testing.T) {
	t.Parallel()

	t.Run("static_floor_zero_error_conditioned_skips", func(t *testing.T) {
		t.Parallel()
		assertWave4StaticFloorZeroErrorSkips(t)
	})
	t.Run("negative_boundary_rejects_error_conditioned_skip", func(t *testing.T) {
		t.Parallel()
		assertWave4RejectsSyntheticErrorSkips(t)
	})
	t.Run("allows_legitimate_capability_and_short_gates", func(t *testing.T) {
		t.Parallel()
		assertWave4AllowsLegitimateGates(t)
	})
}

func assertWave4StaticFloorZeroErrorSkips(t *testing.T) {
	t.Helper()
	root := qualityRepoRoot(t)
	if _, err := fileutil.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("repo root missing go.mod at %s: %v", root, err)
	}

	var violations []errorConditionedSkipViolation
	for _, pkgRel := range wave4SkipGuardPackages {
		pkgDir := filepath.Join(root, pkgRel)
		if _, err := fileutil.Stat(pkgDir); err != nil {
			t.Fatalf("Wave 4 package dir missing at %s: %v", pkgDir, err)
		}
		pkgViolations, err := scanErrorConditionedSkipsInDir(pkgDir)
		if err != nil {
			t.Fatalf("scan %s: %v", pkgRel, err)
		}
		for _, v := range pkgViolations {
			rel, relErr := filepath.Rel(root, v.File)
			if relErr == nil {
				v.File = rel
			}
			violations = append(violations, v)
		}
	}

	if len(violations) > 0 {
		var b strings.Builder
		b.WriteString("error-conditioned t.Skip calls detected in Wave 4 packages (0 allowed):\n")
		for _, v := range violations {
			b.WriteString("  - ")
			b.WriteString(v.String())
			b.WriteByte('\n')
		}
		t.Fatal(b.String())
	}
}

func assertWave4RejectsSyntheticErrorSkips(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	badSrc := `package synthetic

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestSyntheticErrorSkips(t *testing.T) {
	var err error
	if err != nil {
		t.Skipf("failed: %v", err)
	}
	if _, statErr := os.Stat("missing"); os.IsNotExist(statErr) {
		t.Skip("masked missing fixture")
	}
	if errors.Is(err, os.ErrPermission) {
		t.SkipNow()
	}
	if _, lookErr := exec.LookPath("git"); lookErr != nil {
		t.Skip("masked lookpath error")
	}
}
`
	badPath := filepath.Join(dir, "synthetic_bad_skip_test.go")
	if err := fileutil.WriteSecureFile(badPath, []byte(badSrc)); err != nil {
		t.Fatalf("write bad synthetic fixture: %v", err)
	}
	violations, err := scanErrorConditionedSkipsInDir(dir)
	if err != nil {
		t.Fatalf("scan bad synthetic fixture: %v", err)
	}
	if len(violations) != 4 {
		t.Fatalf("expected 4 error-conditioned skip violations, got %d: %v", len(violations), violations)
	}
}

func assertWave4AllowsLegitimateGates(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	goodSrc := `package synthetic

import (
	"runtime"
	"testing"
)

func TestSyntheticLegitimateGates(t *testing.T) {
	if testing.Short() {
		t.Skip("skip slow test in -short mode")
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only subprocess check")
	}
}
`
	goodPath := filepath.Join(dir, "synthetic_good_gate_test.go")
	if err := fileutil.WriteSecureFile(goodPath, []byte(goodSrc)); err != nil {
		t.Fatalf("write good synthetic fixture: %v", err)
	}
	violations, err := scanErrorConditionedSkipsInDir(dir)
	if err != nil {
		t.Fatalf("scan good synthetic fixture: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("expected 0 violations for legitimate capability gates, got %d: %v", len(violations), violations)
	}
}
