package workflow

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestFormatWhatsNextTable_RendersSampleReachability(t *testing.T) {
	out := whatsNextOut{
		Schema: whatsNextSchema,
		SampleReachability: []whatsnext.SampleReachabilitySignal{
			{
				ObjectID:           "BAS-1",
				Kind:               "base_metric",
				SampleTarget:       100,
				ObservedSamples:    2,
				ObservedRatePerDay: 2.0,
				Deadline:           "2026-05-10",
				Reachable:          false,
				Signal:             whatsnext.SignalNotReachableByDeadline,
			},
			{
				ObjectID:             "CRIT-1",
				Kind:                 "criteria",
				SampleTarget:         100,
				ObservedSamples:      20,
				ObservedRatePerDay:   20.0,
				Deadline:             "2026-05-10",
				Reachable:            true,
				ExpectedDecisionDate: "2026-05-06",
				Signal:               "expected decision date: 2026-05-06",
			},
		},
	}

	rendered := formatWhatsNextTable(out)
	assert.Contains(t, rendered, "Sample Target Reachability:")
	assert.Contains(t, rendered, "[BAS-1] (base_metric) 2/100 samples (2.00/day, deadline 2026-05-10) — not reachable by the deadline")
	assert.Contains(t, rendered, "[CRIT-1] (criteria) 20/100 samples (20.00/day, deadline 2026-05-10) — expected decision date: 2026-05-06")
}
