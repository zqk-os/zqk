package vector

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	steerpkg "github.com/zqk-os/zqk/pkg/steer"
	"github.com/zqk-os/zqk/pkg/strutil"
	vectorpkg "github.com/zqk-os/zqk/pkg/vector"
)

// VectorTelemetryEntry captures per-vector evaluation metrics, threshold breach delta,
// and active steering offset for structured CLI telemetry output.
type VectorTelemetryEntry struct {
	VectorID       string              `json:"vector_id" yaml:"vector_id"`
	Dimension      vectorpkg.Dimension `json:"dimension" yaml:"dimension"`
	Score          float64             `json:"score" yaml:"score"`
	Threshold      float64             `json:"threshold" yaml:"threshold"`
	BreachDelta    float64             `json:"breach_delta" yaml:"breach_delta"`
	Weight         float64             `json:"weight" yaml:"weight"`
	SteeringOffset float64             `json:"steering_offset" yaml:"steering_offset"`
	Breached       bool                `json:"breached" yaml:"breached"`
}

func round2(v float64) float64 {
	r := math.Round(v*100) / 100
	if r == 0 {
		return 0
	}
	return r
}

func loadActiveSteeringOffsets(projectRoot string, reg *vectorpkg.Registry) map[string]float64 {
	offsets := make(map[string]float64)
	met := steerpkg.NewMetabolizer(projectRoot, reg, nil)
	st, err := met.LoadState()
	if err != nil || st == nil {
		return offsets
	}
	for id, delta := range st.ActiveOffsets {
		offsets[id] = round2(delta)
	}
	return offsets
}

func buildEvaluationPayload(
	reg *vectorpkg.Registry,
	results []vectorpkg.EvaluationResult,
	activeOffsets map[string]float64,
) (map[string]any, []VectorTelemetryEntry, []string, float64) {
	if activeOffsets == nil {
		activeOffsets = make(map[string]float64)
	}

	var totalWeight, weightedScoreSum float64
	breachedIDs := make([]string, 0)
	entries := make([]VectorTelemetryEntry, 0, len(results))

	for _, res := range results {
		w := 0.5
		if vec, ok := reg.Get(res.VectorID); ok && vec.Weight > 0 {
			w = vec.Weight
		}
		totalWeight += w
		weightedScoreSum += w * res.Score
		if res.Breached {
			breachedIDs = append(breachedIDs, res.VectorID)
		}
		entries = append(entries, VectorTelemetryEntry{
			VectorID:       res.VectorID,
			Dimension:      res.Dimension,
			Score:          round2(res.Score),
			Threshold:      round2(res.Threshold),
			BreachDelta:    round2(res.Score - res.Threshold),
			Weight:         round2(w),
			SteeringOffset: round2(activeOffsets[res.VectorID]),
			Breached:       res.Breached,
		})
	}

	sort.Strings(breachedIDs)
	overallScore := 0.0
	if totalWeight > 0 {
		overallScore = round2(weightedScoreSum / totalWeight)
	}

	payload := map[string]any{
		"results":                 results,
		"overall_health_score":    overallScore,
		"total_evaluated":         len(results),
		"breached_count":          len(breachedIDs),
		"breached_vector_ids":     breachedIDs,
		"telemetry":               entries,
		"active_steering_offsets": activeOffsets,
	}
	return payload, entries, breachedIDs, overallScore
}

func renderEvaluationText(
	outWriter io.Writer,
	entries []VectorTelemetryEntry,
	breachedIDs []string,
	overallScore float64,
) {
	fmt.Fprintln(outWriter, "📊 Vector Evaluation Results:")
	fmt.Fprintln(outWriter, strings.Repeat("─", 88))
	for _, entry := range entries {
		statusIndicator := strutil.GlyphSuccess + " PASS"
		if entry.Breached {
			statusIndicator = strutil.GlyphFailure + " BREACH"
		}
		fmt.Fprintf(outWriter, "  • %-16s (%-12s): %.2f / %.2f  delta=%+.2f  offset=%+.2f  [%s]\n",
			entry.VectorID, entry.Dimension, entry.Score, entry.Threshold,
			entry.BreachDelta, entry.SteeringOffset, statusIndicator)
	}
	fmt.Fprintln(outWriter, strings.Repeat("─", 88))
	fmt.Fprintf(outWriter, "Overall Weighted Health Score: %.2f / 1.00 (Breached: %d/%d)\n",
		overallScore, len(breachedIDs), len(entries))
	if len(breachedIDs) > 0 {
		fmt.Fprintf(outWriter, "Breached Vectors: %s\n", strings.Join(breachedIDs, ", "))
	}
	fmt.Fprintf(outWriter, strutil.GlyphSuccess+" Dispatched event '%s' (%d evaluations)\n", vectorpkg.EventVectorEvaluated, len(entries))
	if len(breachedIDs) > 0 {
		fmt.Fprintf(outWriter, strutil.GlyphWarning+"  Dispatched event '%s' (%d breaches)\n", vectorpkg.EventVectorThresholdBreach, len(breachedIDs))
	}
}
