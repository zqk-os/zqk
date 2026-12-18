package workflow

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestApplyWhatsNextTelemetrySignals_SurfacesGlossaryDiscoveryTip(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	out := whatsNextOut{Schema: whatsNextSchema}
	applyWhatsNextTelemetrySignals(&out, root)

	require.NotEmpty(t, out.ObserverTips)
	found := false
	for _, tip := range out.ObserverTips {
		if strings.Contains(tip, "schema-grouped") && strings.Contains(tip, paths.CLIUsage("glossary")) {
			found = true
			break
		}
	}
	assert.True(t, found, "whats-next observer tips must surface glossary discovery")

	txt := formatWhatsNextTable(out)
	assert.Contains(t, txt, "Observer Recommendations:")
	assert.Contains(t, txt, whatsnext.GlossaryDiscoveryTip())
}
