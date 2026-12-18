package whatsnext

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestGlossaryDiscoveryTip_SurfacesExplainAndSchemeFilter(t *testing.T) {
	t.Parallel()
	tip := GlossaryDiscoveryTip()
	assert.Contains(t, tip, "schema-grouped")
	assert.Contains(t, tip, paths.CLIUsage("explain", "<TERM>"))
	assert.Contains(t, tip, paths.CLIUsage("glossary"))
	assert.Contains(t, tip, "--scheme")
	assert.Contains(t, tip, "VOC-KERNEL-ACRONYMS")
	assert.Contains(t, tip, "ARCHITECTURE")
	assert.Contains(t, tip, "CLI")
	assert.Contains(t, tip, "PROCESS")
}

func TestAppendGlossaryDiscoveryTip_Idempotent(t *testing.T) {
	t.Parallel()
	once := AppendGlossaryDiscoveryTip(nil)
	require.Len(t, once, 1)
	assert.True(t, strings.Contains(once[0], "schema-grouped"))

	twice := AppendGlossaryDiscoveryTip(once)
	require.Len(t, twice, 1, "must not duplicate glossary tip")

	withOther := AppendGlossaryDiscoveryTip([]string{"commit frequently"})
	require.Len(t, withOther, 2)
	assert.Equal(t, "commit frequently", withOther[0])
	assert.Contains(t, withOther[1], paths.CLIUsage("glossary"))
}
