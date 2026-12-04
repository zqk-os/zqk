package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
)

func TestApplySearchComplianceSignal_SurfacesCueAndText(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// No telemetry -> no signal, no noise.
	outEmpty := whatsNextOut{Schema: whatsNextSchema}
	applySearchComplianceSignal(&outEmpty, root)
	assert.Nil(t, outEmpty.SearchCompliance)
	assert.Empty(t, outEmpty.ObserverTips)

	// Record 1 compliant + 1 non-compliant -> 50% ratio triggers steering cue.
	require.NoError(t, interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 "zgrep",
		Compliant:            true,
		CommandLine:          `zqk grep --ast "Foo" pkg/`,
		EstimatedTokensSaved: 6000,
	}))
	require.NoError(t, interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Kind:        interceptor.ComplianceKindRawSearchIntercepted,
		Tool:        "grep",
		Compliant:   false,
		CommandLine: `grep -rn "Foo" pkg/`,
	}))

	out := whatsNextOut{Schema: whatsNextSchema}
	applySearchComplianceSignal(&out, root)
	require.NotNil(t, out.SearchCompliance)
	assert.True(t, out.SearchCompliance.NonCompliant)
	assert.InDelta(t, 50.0, out.SearchCompliance.Summary.ComplianceRatioPct, 0.01)
	require.Len(t, out.ObserverTips, 1)
	assert.Contains(t, out.ObserverTips[0], "zqk grep --roi --since 24h")

	txt := formatWhatsNextTable(out)
	assert.Contains(t, txt, "Search Compliance (24h): 50.0% (1/2 zgrep, 1 raw, ~6000 tokens saved)")
}
