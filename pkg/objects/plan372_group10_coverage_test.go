package objects

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeTempSpecIndex(t *testing.T, root, content string) {
	t.Helper()
	dir := filepath.Join(root, paths.ProcessInternalDir)
	require.NoError(t, fileutil.EnsureDir(dir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(dir, "spec_index.json"), []byte(content)))
}

func TestPlan372Group10_KernelCritical_FallbackPaths(t *testing.T) {
	// Warm global spec loader for KindGoal before switching to a root without spec_index.json.
	goalSpec, err := GetGlobalSpecLoader().LoadSpecWithInheritance(KindGoal + yamlExt)
	require.NoError(t, err)
	require.NotNil(t, goalSpec)

	emptyRoot := t.TempDir()
	t.Chdir(emptyRoot)

	assert.Nil(t, ListKernelCriticalKinds())
	assert.False(t, IsKernelCriticalKind(""))
	assert.False(t, IsKernelCriticalKind("unknown_kind_plan372_g10"))
	assert.True(t, IsKernelCriticalKind(KindGoal))

	badRoot := t.TempDir()
	writeTempSpecIndex(t, badRoot, "{invalid-json")
	t.Chdir(badRoot)
	assert.Nil(t, ListKernelCriticalKinds())
}

func TestPlan372Group10_KernelCritical_DirectIndexLoad(t *testing.T) {
	root := t.TempDir()
	indexJSON := `{
		"version": "1",
		"kinds": {
			"custom_crit": {"kind": "custom_crit", "storage_profile": "cas_entity", "kernel_critical": true},
			"custom_ephem": {"kind": "custom_ephem", "storage_profile": "stream", "kernel_critical": false}
		}
	}`
	writeTempSpecIndex(t, root, indexJSON)
	t.Chdir(root)

	cases := []struct {
		kind string
		want bool
	}{
		{kind: "custom_crit", want: true},
		{kind: "custom_ephem", want: false},
		{kind: "absent_kind", want: false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, IsKernelCriticalKind(tc.kind), "kind=%s", tc.kind)
	}
	assert.Equal(t, []string{"custom_crit"}, ListKernelCriticalKinds())
}

func TestPlan372Group10_PrewarmGlobals_AndErrorPaths(t *testing.T) {
	ResetGlobalKindMapperForTesting()
	ResetGlobalFieldRegistryForTesting()
	t.Cleanup(func() {
		ResetGlobalKindMapperForTesting()
		ResetGlobalFieldRegistryForTesting()
	})

	PrewarmGlobalsForProjectRoot("")
	DrainPrewarmForTesting()

	tmpRoot := t.TempDir()
	t.Chdir(tmpRoot)

	specsDir := filepath.Join(tmpRoot, paths.ProcessInternalObjectSpecsDir)
	require.NoError(t, fileutil.EnsureDir(datacell.ProcessPrimaryDir(tmpRoot)))
	require.NoError(t, fileutil.EnsureDir(specsDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(specsDir, "broken.yaml"), []byte(":::invalid_yaml")))

	PrewarmGlobalsForProjectRoot(tmpRoot)
	DrainPrewarmForTesting()

	mapper := GetGlobalKindMapper()
	require.NotNil(t, mapper)
	assert.Contains(t, mapper.GetAllKinds(), "broken")
}
