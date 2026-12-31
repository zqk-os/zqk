package workflow

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/gitevidence"
)

func TestOffMainEvidenceAdvisories_OmittedAndRendered(t *testing.T) {
	t.Parallel()

	outEmpty := whatsNextOut{Schema: whatsNextSchema}
	rawEmpty, err := json.Marshal(outEmpty)
	require.NoError(t, err)
	assert.NotContains(t, string(rawEmpty), `"off_main_evidence_advisories"`)
	assert.NotContains(t, formatWhatsNextTable(outEmpty), "Off-Main Completion Evidence Advisories")

	out := whatsNextOut{
		Schema: whatsNextSchema,
		OffMainEvidenceAdvisories: []gitevidence.OffMainEvidenceItem{
			{
				PlanID:        "PRI-344-ADV-1",
				BLIID:         "BLI-344-ADV-1",
				BranchName:    "feat/stranded",
				DefaultBranch: "origin/main",
				OffMainSHAs:   []string{"deadbeef12"},
				RecoveryHint:  "Push and merge branch \"feat/stranded\" into origin/main via PR",
			},
		},
	}

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"off_main_evidence_advisories"`)
	assert.Contains(t, string(raw), `"BLI-344-ADV-1"`)

	table := formatWhatsNextTable(out)
	assert.Contains(t, table, "Off-Main Completion Evidence Advisories (non-blocking):")
	assert.Contains(t, table, "BLI-344-ADV-1 (plan PRI-344-ADV-1): commits [deadbeef12] not on origin/main")
}
