package eval

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runEvalSubcmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewEvalCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestEvalReduceHelp_IncludesSchemaAndRunsDirDocs_GH3731(t *testing.T) {
	out, err := runEvalSubcmd(t, "reduce", "--help")
	require.NoError(t, err)

	for _, expected := range []string{
		"Scenario-Set YAML Schema",
		"scenarios",
		"rubrics",
		"rubric_id",
		"check_type",
		"--runs-dir",
		"--validate-only",
		"--print-example",
		"baseline",
		"skill_text",
		"candidate_reduced",
	} {
		assert.Contains(t, out, expected)
	}
	for _, ct := range pkgeval.SupportedCheckTypes() {
		assert.Contains(t, out, ct)
	}
}

func TestEvalReducePrintExampleAndValidateOnly_GH3731(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	exampleYAML, err := runEvalSubcmd(t, "reduce", "--print-example")
	require.NoError(t, err)
	assert.Contains(t, exampleYAML, "scenarios:")
	assert.Contains(t, exampleYAML, "--runs-dir")

	examplePath := filepath.Join(root, "example.yaml")
	require.NoError(t, fileutil.WriteFile(examplePath, []byte(exampleYAML), paths.FilePerm644))

	out, err := runEvalSubcmd(t, "reduce", "--scenario-set", examplePath, "--validate-only")
	require.NoError(t, err)
	assert.Contains(t, out, "is valid")

	emptyRunsDir := filepath.Join(root, "empty-runs")
	require.NoError(t, fileutil.MkdirAll(emptyRunsDir, paths.DirPerm755))
	_, err = runEvalSubcmd(t, "reduce", "--scenario-set", examplePath, "--runs-dir", emptyRunsDir, "--validate-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--runs-dir")

	runsDir := filepath.Join(root, "runs")
	for _, arm := range []string{"baseline", "skill_text"} {
		require.NoError(t, fileutil.MkdirAll(filepath.Join(runsDir, arm, "SCN-001", "run-1"), paths.DirPerm755))
	}
	out, err = runEvalSubcmd(t, "reduce", "--scenario-set", examplePath, "--runs-dir", runsDir, "--validate-only")
	require.NoError(t, err)
	assert.Contains(t, out, "is valid")

	_, err = runEvalSubcmd(t, "reduce", "--scenario-set", examplePath, "--runs-dir", filepath.Join(root, "missing-runs"), "--validate-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--runs-dir")
}

func TestEvalReduceStrictYAML_RejectsUnknownKeys_GH3731(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	cases := []struct {
		name    string
		yaml    string
		wantKey string
	}{
		{
			name: "unknown_top_level_rubric_items",
			yaml: `id: SET-BAD-1
scenarios:
  - id: SCN-1
    task: Review
    rubric_id: review
rubric_items:
  - id: i1
`,
			wantKey: "rubric_items",
		},
		{
			name: "unknown_scenario_rubric_ref",
			yaml: `id: SET-BAD-2
scenarios:
  - id: SCN-1
    task: Review
    rubric_ref: review
`,
			wantKey: "rubric_ref",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name+".yaml")
			require.NoError(t, fileutil.WriteFile(path, []byte(tc.yaml), paths.FilePerm644))

			_, err := runEvalSubcmd(t, "reduce", "--scenario-set", path, "--validate-only")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantKey)
		})
	}
}

func TestEvalReduceErrors_SelfDescribingCheckTypeAndRubricID_GH3731(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	badCheckPath := filepath.Join(root, "bad-check.yaml")
	badCheckYAML := `id: SET-BAD-CHECK
scenarios:
  - id: SCN-1
    task: Review
    rubric_id: RUB-1
rubrics:
  - id: RUB-1
    items:
      - id: i-1
        check_type: bogus_check
        pattern: "x"
`
	require.NoError(t, fileutil.WriteFile(badCheckPath, []byte(badCheckYAML), paths.FilePerm644))
	_, err := runEvalSubcmd(t, "reduce", "--scenario-set", badCheckPath, "--validate-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unsupported check_type "bogus_check"`)
	for _, ct := range pkgeval.SupportedCheckTypes() {
		assert.Contains(t, err.Error(), ct)
	}

	missingRubricIDPath := filepath.Join(root, "missing-rubric-id.yaml")
	missingRubricIDYAML := `id: SET-MISSING-RUBRIC
scenarios:
  - id: SCN-1
    task: Review
rubrics:
  - id: RUB-INLINE
    items:
      - id: i-1
        check_type: text_present
        target: review.md
        pattern: "Finding:"
`
	require.NoError(t, fileutil.WriteFile(missingRubricIDPath, []byte(missingRubricIDYAML), paths.FilePerm644))
	_, err = runEvalSubcmd(t, "reduce", "--scenario-set", missingRubricIDPath, "--validate-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rubric_id")
	assert.Contains(t, err.Error(), "RUB-INLINE")
	assert.Contains(t, err.Error(), "review")

	unknownRubricIDPath := filepath.Join(root, "unknown-rubric-id.yaml")
	unknownRubricIDYAML := `id: SET-UNKNOWN-RUBRIC
scenarios:
  - id: SCN-1
    task: Review
    rubric_id: NO-SUCH-RUBRIC
rubrics:
  - id: RUB-INLINE
    items:
      - id: i-1
        check_type: text_present
        target: review.md
        pattern: "Finding:"
`
	require.NoError(t, fileutil.WriteFile(unknownRubricIDPath, []byte(unknownRubricIDYAML), paths.FilePerm644))
	_, err = runEvalSubcmd(t, "reduce", "--scenario-set", unknownRubricIDPath, "--validate-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rubric_id")
	assert.Contains(t, err.Error(), "NO-SUCH-RUBRIC")
	assert.Contains(t, err.Error(), "RUB-INLINE")
	assert.Contains(t, err.Error(), "review")
}
