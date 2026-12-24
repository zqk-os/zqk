package vet

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var plan131DogfoodPackages = []string{
	"pkg/vet",
	"pkg/releasegate",
	"pkg/community",
}

func discoverDogfoodProductionGoFiles(t *testing.T, repoRoot string, pkgDirs []string) []string {
	t.Helper()
	var files []string
	for _, pkgDir := range pkgDirs {
		absPkg := filepath.Join(repoRoot, filepath.FromSlash(pkgDir))
		err := filepath.WalkDir(absPkg, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			files = append(files, filepath.ToSlash(rel))
			return nil
		})
		require.NoError(t, err, "walk %s", pkgDir)
	}
	sort.Strings(files)
	return files
}

func TestPlan131_QAASTSelfDogfood_StaticFloorInvariant(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	files := discoverDogfoodProductionGoFiles(t, repoRoot, plan131DogfoodPackages)
	require.GreaterOrEqual(t, len(files), 35, "expected at least 35 production Go files across pkg/vet, pkg/releasegate, and pkg/community")

	findings, err := CheckQAAST(repoRoot, files)
	require.NoError(t, err)
	assert.Empty(t, findings, "expected zero blocking qa_ast findings across dogfooded packages")

	assertQAASTPasses(t, repoRoot, files)
}

func TestPlan131_QAASTSelfDogfood_OperationalDynamicProof(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	const selfTestRel = "pkg/vet/qa_ast_self_dogfood_test.go"
	prodFiles := discoverDogfoodProductionGoFiles(t, repoRoot, plan131DogfoodPackages)
	combined := append(append([]string{}, prodFiles...), selfTestRel)

	combinedFindings, err := CheckQAAST(repoRoot, combined)
	require.NoError(t, err)
	assert.Empty(t, combinedFindings, "expected combined production + self-dogfood file set to report 0 qa_ast findings")

	selfFindings, err := CheckQAAST(repoRoot, []string{selfTestRel})
	require.NoError(t, err)
	assert.Empty(t, selfFindings, "expected self-dogfood regression test itself to report 0 qa_ast findings")

	assertQAASTPasses(t, repoRoot, combined)
}

func TestPlan131_QAASTSelfDogfood_NegativeAdversarialBoundary(t *testing.T) {
	cases := []struct {
		name          string
		relPath       string
		src           string
		wantCheckID   string
		wantSubstring string
	}{
		{
			name:    "swallowed_error_discard",
			relPath: "swallowed_error.go",
			src: `package sample

import "strconv"

func parseIgnored(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}
`,
			wantCheckID:   "qa_ast/error_handling_debt",
			wantSubstring: "Potential swallowed error",
		},
		{
			name:          "oversized_function_over_100_lines",
			relPath:       "oversized_func.go",
			src:           buildLongFunctionFixture(105),
			wantCheckID:   "qa_ast/abstraction_violation",
			wantSubstring: "too long",
		},
		{
			name:    "verbose_map_type_assertion_extraction",
			relPath: "verbose_map_extract.go",
			src: `package sample

func extractKind(m map[string]any) string {
	if v, ok := m["k"].(string); ok && v != "" {
		return v
	}
	return ""
}
`,
			wantCheckID:   "qa_ast/abstraction_violation",
			wantSubstring: "Verbose map extraction",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeTempGoFile(t, root, tc.relPath, tc.src)

			findings, err := CheckQAAST(root, []string{tc.relPath})
			require.NoError(t, err)
			require.Len(t, findings, 1, "expected CheckQAAST to flag adversarial fixture %s", tc.name)
			assert.Equal(t, SeverityError, findings[0].Severity)
			assert.Equal(t, tc.wantCheckID, findings[0].CheckID)
			assert.Contains(t, findings[0].Message, tc.wantSubstring)
		})
	}
}
