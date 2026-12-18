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

func TestCEFEvalTemplates_ValidateCleanlyAgainstHardenedPackages(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	tmplDir := filepath.Join(repoRoot, ".zqk", "eval", "templates")
	entries, err := fileutil.ReadDir(tmplDir)
	require.NoError(t, err)

	var cefTemplates []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, "cef-") && strings.HasSuffix(name, ".yaml") {
			cefTemplates = append(cefTemplates, filepath.Join(tmplDir, name))
		}
	}
	require.NotEmpty(t, cefTemplates, "expected at least one .zqk/eval/templates/cef-*.yaml eval template")

	coveredPrefixes := make(map[string]bool)
	for _, path := range cefTemplates {
		name := filepath.Base(path)
		tmpl, loadErr := eval.LoadTemplate(path)
		require.NoError(t, loadErr, "zqk eval validate equivalent LoadTemplate must succeed for %s", path)
		assert.Equal(t, "eval_template", tmpl.Kind, name)
		assert.NotEmpty(t, tmpl.TemplateID, name)
		assert.NotEmpty(t, tmpl.Title, name)
		assert.NotEmpty(t, tmpl.Dimensions, "CEF templates must declare Diamond Scale dimensions: %s", name)

		for _, axis := range requiredDiamondAxes {
			_, ok := tmpl.Dimensions[axis]
			assert.True(t, ok, "%s missing diamond axis %s", name, axis)
		}

		patterns := tmpl.Target.Patterns
		require.NotEmpty(t, patterns, "CEF template %s must target hardened packages", name)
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
		assert.True(t, coveredPrefixes[prefix],
			"hardened package %s must appear in at least one CEF eval template target pattern", prefix)
	}
}

func TestAllRepoEvalTemplates_LoadAndValidate(t *testing.T) {
	t.Parallel()

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)

	tmplDir := filepath.Join(repoRoot, ".zqk", "eval", "templates")
	entries, err := fileutil.ReadDir(tmplDir)
	require.NoError(t, err)

	var count int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yaml") {
			continue
		}
		count++
		path := filepath.Join(tmplDir, ent.Name())
		t.Run(ent.Name(), func(t *testing.T) {
			t.Parallel()
			tmpl, loadErr := eval.LoadTemplate(path)
			require.NoError(t, loadErr)
			require.NoError(t, eval.ValidateTemplate(tmpl))
		})
	}
	require.GreaterOrEqual(t, count, 3, "expected go-ast, prompt-boot, and cef templates")
}
