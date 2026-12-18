package eval_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	cefTemplateGlobPrefix  = "cef-"
	yamlSuffix             = ".yaml"
	evalTemplateKind       = "eval_template"
	msgMissingCEFTemplates = "expected at least one .zqk/eval/templates/cef-*.yaml eval template"
	msgMissingAxes         = "CEF templates must declare Diamond Scale dimensions"
	msgMissingTargets      = "CEF template must target hardened packages"
	msgMissingCoverage     = "hardened package must appear in at least one CEF eval template target pattern"
	msgMissingAxis         = "%s missing diamond axis %s"
	msgMinTemplateCount    = "expected go-ast, prompt-boot, and cef templates"
)

// requiredDiamondAxes are the CEF Diamond Scale core axes that post-hardening
// eval templates must declare (CRIT-1797565603260332000-5dc56324 static floor).
var requiredDiamondAxes = []string{"RDB", "MNT", "TST", "REL", "OBS", "RCV", "SEC", "ROB"}

// hardenedPackagePrefixes are Cycle 1–3 packages the CEF re-audit templates must cover.
var hardenedPackagePrefixes = []string{
	"pkg/mcp",
	"pkg/vds",
	"pkg/systemcheck",
	"pkg/quality",
	"cmd/zqk/system",
	"cmd/zqk/scheduler",
	"cmd/zqk/app",
}

func evalTemplatesDir(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	return filepath.Join(repoRoot, ".zqk", "eval", "templates")
}

func listEvalTemplateYAML(t *testing.T, tmplDir string) []string {
	t.Helper()
	entries, err := fileutil.ReadDir(tmplDir)
	require.NoError(t, err)
	var paths []string
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), yamlSuffix) {
			continue
		}
		paths = append(paths, filepath.Join(tmplDir, ent.Name()))
	}
	return paths
}

func filterCEFEvalTemplates(paths []string) []string {
	var out []string
	for _, path := range paths {
		name := filepath.Base(path)
		if strings.HasPrefix(name, cefTemplateGlobPrefix) {
			out = append(out, path)
		}
	}
	return out
}

func TestCEFEvalTemplates_ValidateCleanlyAgainstHardenedPackages(t *testing.T) {
	t.Parallel()

	tmplDir := evalTemplatesDir(t)
	cefTemplates := filterCEFEvalTemplates(listEvalTemplateYAML(t, tmplDir))
	require.NotEmpty(t, cefTemplates, msgMissingCEFTemplates)

	coveredPrefixes := make(map[string]bool)
	for _, path := range cefTemplates {
		name := filepath.Base(path)
		tmpl, loadErr := eval.LoadTemplate(path)
		require.NoError(t, loadErr, name)
		assert.Equal(t, evalTemplateKind, tmpl.Kind, name)
		assert.NotEmpty(t, tmpl.TemplateID, name)
		assert.NotEmpty(t, tmpl.Title, name)
		assert.NotEmpty(t, tmpl.Dimensions, "%s: %s", name, msgMissingAxes)

		for _, axis := range requiredDiamondAxes {
			_, ok := tmpl.Dimensions[axis]
			assert.True(t, ok, msgMissingAxis, name, axis)
		}

		patterns := tmpl.Target.Patterns
		require.NotEmpty(t, patterns, "%s: %s", name, msgMissingTargets)
		for _, prefix := range hardenedPackagePrefixes {
			for _, pat := range patterns {
				if strings.Contains(pat, prefix) {
					coveredPrefixes[prefix] = true
					break
				}
			}
		}
	}

	for _, prefix := range hardenedPackagePrefixes {
		assert.True(t, coveredPrefixes[prefix], "%s: %s", prefix, msgMissingCoverage)
	}
}

func TestAllRepoEvalTemplates_LoadAndValidate(t *testing.T) {
	t.Parallel()

	paths := listEvalTemplateYAML(t, evalTemplatesDir(t))
	require.GreaterOrEqual(t, len(paths), 3, msgMinTemplateCount)

	for _, path := range paths {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tmpl, loadErr := eval.LoadTemplate(path)
			require.NoError(t, loadErr)
			require.NoError(t, eval.ValidateTemplate(tmpl))
		})
	}
}
