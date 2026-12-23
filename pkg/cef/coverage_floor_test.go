package cef

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildValidTestScorecard(grade int) *DiamondScorecard {
	axes := make(map[string]AxisGrade, len(CoreAxes))
	for _, axis := range CoreAxes {
		axes[axis] = AxisGrade{
			Grade:      grade,
			Confidence: 0.9,
			Drivers:    []string{"verified-driver"},
		}
	}
	return &DiamondScorecard{
		CEFVersion: CEFVersion020,
		AssessedAt: "2026-12-23T18:00:00Z",
		Axes:       axes,
		OptionalAxes: map[string]AxisGrade{
			"OPS": {Grade: grade, Confidence: 0.9, Drivers: []string{"ops-driver"}},
			"CMP": {Grade: grade, Confidence: 0.9, Drivers: []string{"cmp-driver"}},
			"MOD": {Grade: grade, Confidence: 0.9, Drivers: []string{"mod-driver"}},
		},
	}
}

func TestDiamondScorecard_MatrixRowAndOptionalAxes(t *testing.T) {
	t.Parallel()

	var nilSC *DiamondScorecard
	assert.Nil(t, nilSC.MatrixRow())
	assert.Nil(t, nilSC.SortedOptionalAxes())
	assert.Equal(t, 0, nilSC.EnvelopeMin())

	emptyAxesSC := &DiamondScorecard{}
	assert.Equal(t, 0, emptyAxesSC.EnvelopeMin())
	assert.Nil(t, emptyAxesSC.SortedOptionalAxes())

	partialSC := &DiamondScorecard{
		Axes: map[string]AxisGrade{
			"RDB": {Grade: 4, Confidence: 0.8, Drivers: []string{"d1"}},
		},
	}
	assert.Equal(t, 4, partialSC.EnvelopeMin())

	sc := buildValidTestScorecard(4)
	sc.Axes["SEC"] = AxisGrade{Grade: 5, Confidence: 0.95, Drivers: []string{"sec-driver"}}
	assert.Equal(t, []string{"4", "4", "4", "4", "4", "4", "5", "4", "4"}, sc.MatrixRow())
	assert.Equal(t, []string{"CMP", "MOD", "OPS"}, sc.SortedOptionalAxes())
}

func TestDiamondScorecard_ValidationAndIOBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func(*DiamondScorecard) *DiamondScorecard
		wantErr string
	}{
		{name: "nil scorecard", mutate: func(*DiamondScorecard) *DiamondScorecard { return nil }, wantErr: "must not be nil"},
		{name: "bad version", mutate: func(s *DiamondScorecard) *DiamondScorecard { s.CEFVersion = "9.9.9"; return s }, wantErr: "unsupported cef_version"},
		{name: "missing assessed_at", mutate: func(s *DiamondScorecard) *DiamondScorecard { s.AssessedAt = ""; return s }, wantErr: "assessed_at is required"},
		{name: "nil axes", mutate: func(s *DiamondScorecard) *DiamondScorecard { s.Axes = nil; return s }, wantErr: "axes is required"},
		{name: "missing core axis", mutate: func(s *DiamondScorecard) *DiamondScorecard { delete(s.Axes, "ROB"); return s }, wantErr: "missing required axis ROB"},
		{name: "grade too low", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.Axes["RDB"] = AxisGrade{Grade: 0, Confidence: 0.5, Drivers: []string{"d"}}
			return s
		}, wantErr: "out of range [1,5]"},
		{name: "grade too high", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.Axes["RDB"] = AxisGrade{Grade: 6, Confidence: 0.5, Drivers: []string{"d"}}
			return s
		}, wantErr: "out of range [1,5]"},
		{name: "confidence out of range", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.Axes["RDB"] = AxisGrade{Grade: 4, Confidence: 1.5, Drivers: []string{"d"}}
			return s
		}, wantErr: "out of range [0,1]"},
		{name: "empty drivers", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.Axes["RDB"] = AxisGrade{Grade: 4, Confidence: 0.9}
			return s
		}, wantErr: "at least one driver"},
		{name: "too many drivers", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.Axes["RDB"] = AxisGrade{Grade: 4, Confidence: 0.9, Drivers: []string{"1", "2", "3", "4", "5", "6"}}
			return s
		}, wantErr: "exceed max of 5"},
		{name: "invalid optional axis", mutate: func(s *DiamondScorecard) *DiamondScorecard {
			s.OptionalAxes["CMP"] = AxisGrade{Grade: 0, Confidence: 0.5, Drivers: []string{"d"}}
			return s
		}, wantErr: "axis CMP grade 0"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sc := tc.mutate(buildValidTestScorecard(4))
			err := sc.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	_, err := ParseDiamondScorecard([]byte("{invalid-json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse diamond scorecard")

	_, err = EmitDiamondScorecard(nil)
	require.Error(t, err)
	_, err = EmitDiamondScorecard(&DiamondScorecard{CEFVersion: "bad"})
	require.Error(t, err)

	tmpDir := t.TempDir()
	_, err = LoadDiamondScorecardFile(filepath.Join(tmpDir, "missing.json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load diamond scorecard")

	err = WriteDiamondScorecardFile(filepath.Join(tmpDir, "invalid.json"), nil)
	require.Error(t, err)

	validPath := filepath.Join(tmpDir, "valid.json")
	require.NoError(t, WriteDiamondScorecardFile(validPath, buildValidTestScorecard(4)))

	// Writing to an existing directory path must fail closed.
	err = WriteDiamondScorecardFile(tmpDir, buildValidTestScorecard(4))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write diamond scorecard")

	valid := buildValidTestScorecard(4)
	invalid := &DiamondScorecard{CEFVersion: "bad"}
	_, err = CompareDiamondScorecards(nil, valid)
	require.Error(t, err)
	_, err = CompareDiamondScorecards(invalid, valid)
	require.Error(t, err)
	_, err = CompareDiamondScorecards(valid, invalid)
	require.Error(t, err)
}

func TestValidatePost114Scorecard_ErrorBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	priorPath := filepath.Join(tmpDir, "prior.json")
	currentPath := filepath.Join(tmpDir, "current.json")
	lowPath := filepath.Join(tmpDir, "low.json")
	regressedPath := filepath.Join(tmpDir, "regressed.json")
	inventoryPath := filepath.Join(tmpDir, "inventory.md")

	require.NoError(t, WriteDiamondScorecardFile(priorPath, buildValidTestScorecard(4)))
	require.NoError(t, WriteDiamondScorecardFile(currentPath, buildValidTestScorecard(4)))
	require.NoError(t, WriteDiamondScorecardFile(lowPath, buildValidTestScorecard(3)))

	regressed := buildValidTestScorecard(4)
	regressed.Axes["TST"] = AxisGrade{Grade: 3, Confidence: 0.9, Drivers: []string{"regressed"}}
	require.NoError(t, WriteDiamondScorecardFile(regressedPath, regressed))

	// Missing post-114 or prior scorecard fails closed.
	require.Error(t, ValidatePost114Scorecard(filepath.Join(tmpDir, "absent.json"), priorPath, inventoryPath))
	require.Error(t, ValidatePost114Scorecard(currentPath, filepath.Join(tmpDir, "absent.json"), inventoryPath))

	// Axis regression fails closed.
	err := ValidatePost114Scorecard(regressedPath, priorPath, inventoryPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "core axis TST regressed")

	// Below-floor envelope minimum fails closed even when prior was also low.
	err = ValidatePost114Scorecard(lowPath, lowPath, inventoryPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "below required floor")

	// Missing inventory file fails closed.
	err = ValidatePost114Scorecard(currentPath, priorPath, filepath.Join(tmpDir, "missing-inv.md"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read follow-up inventory")

	// Malformed inventory fails closed.
	require.NoError(t, fileutil.WriteFile(inventoryPath, []byte("# No summary table\n"), paths.FilePerm644))
	err = ValidatePost114Scorecard(currentPath, priorPath, inventoryPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "validate follow-up inventory")

	// Inventory with non-114 Applied count fails closed.
	partialInv := strings.Join([]string{
		"## Summary",
		"| Disposition | Count |",
		"| :--- | :---: |",
		"| Applied | 1 |",
		"| Still open | 0 |",
		"| Intentionally deferred | 0 |",
		"| Total | 1 |",
		"",
		"## Findings",
		"| ID | Recommendation | Disposition | Notes |",
		"| :--- | :--- | :--- | :--- |",
		"| F-TST-001 | Clean up | Applied | done |",
	}, "\n")
	require.NoError(t, fileutil.WriteFile(inventoryPath, []byte(partialInv), paths.FilePerm644))
	err = ValidatePost114Scorecard(currentPath, priorPath, inventoryPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected 114/114 Applied")
}

func TestCheckTestHygieneGuards_ASTAndDirectoryBoundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// Missing root directory fails closed.
	_, err := CheckTestHygieneGuards(filepath.Join(tmpDir, "does-not-exist"))
	require.Error(t, err)

	// Nested .git and testdata directories must be skipped while regular subdirs are scanned.
	for _, sub := range []string{".git", "testdata", "nested"} {
		require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, sub), paths.DirPerm755))
	}
	badIgnored := []byte("package ignored\nimport \"time\"\nfunc f() { time.Sleep(1) }\n")
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmpDir, ".git", "ignored_test.go"), badIgnored, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmpDir, "testdata", "ignored_test.go"), badIgnored, paths.FilePerm644))

	nestedSrc := strings.Join([]string{
		"package nested",
		"import (",
		"\t\"errors\"",
		"\t\"os\"",
		"\t\"testing\"",
		"\tclk \"time\"",
		")",
		"func TestSample(t *testing.T) {",
		"\tvar err error",
		"\tif errors.Is(err, os.ErrNotExist) {",
		"\t\tt.Skip(\"missing\")",
		"\t}",
		"\tif os.IsNotExist(err) {",
		"\t\tt.SkipNow()",
		"\t}",
		"\tclk.Sleep(1) // cef:allow-sleep approved",
		"",
		"\tclk.Sleep(2)",
		"}",
	}, "\n")
	require.NoError(t, fileutil.WriteFile(filepath.Join(tmpDir, "nested", "sample_test.go"), []byte(nestedSrc), paths.FilePerm644))

	violations, err := CheckTestHygieneGuards(tmpDir)
	require.NoError(t, err)
	assert.Len(t, violations, 3)

	// Dot-imported time.Sleep is detected.
	dotDir := t.TempDir()
	dotSrc := "package dotpkg\nimport . \"time\"\nfunc f() { Sleep(1) }\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(dotDir, "dot_test.go"), []byte(dotSrc), paths.FilePerm644))
	dotViolations, err := CheckTestHygieneGuards(dotDir)
	require.NoError(t, err)
	assert.Len(t, dotViolations, 1)

	// Syntax error in a _test.go file fails closed.
	brokenDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(brokenDir, "broken_test.go"), []byte("package broken\nfunc (\n"), paths.FilePerm644))
	_, err = CheckTestHygieneGuards(brokenDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse test file")
}
