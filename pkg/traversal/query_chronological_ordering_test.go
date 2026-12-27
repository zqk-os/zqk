package traversal_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Timestamp fields must compare chronologically against date-only and RFC3339
// literals (BLI-1798277239714881000-1e36f24d / PRI-1798277239622914000-d04d8e55).

func chronologicalIndex() *traversal.GraphIndex {
	idx := traversal.NewGraphIndex()
	idx.AddNode("T-BEFORE", "priority_plan", map[string]any{"created_at": "2026-12-25T23:59:59Z"})
	idx.AddNode("T-MIDNIGHT", "priority_plan", map[string]any{"created_at": "2026-12-26T00:00:00Z"})
	idx.AddNode("T-FRACTION", "priority_plan", map[string]any{"created_at": "2026-12-26T00:00:00.5Z"})
	idx.AddNode("T-WEST", "priority_plan", map[string]any{"created_at": "2026-12-25T20:00:00-08:00"})
	idx.AddNode("T-EAST", "priority_plan", map[string]any{"created_at": "2026-12-26T05:00:00+09:00"})
	idx.AddNode("T-TIME", "priority_plan", map[string]any{"created_at": time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)})
	idx.AddNode("T-DATE", "priority_plan", map[string]any{"created_at": "2026-12-26"})
	idx.AddNode("T-NULL", "priority_plan", map[string]any{"created_at": nil})
	idx.AddNode("T-MISSING", "priority_plan", map[string]any{"status": "active"})
	return idx
}

func TestExecute_TimestampOrderingIsChronological(t *testing.T) {
	cases := []struct {
		name  string
		where string
		want  []string
	}{
		{"gte date-only literal", `p.created_at >= '2026-12-26'`, []string{"T-DATE", "T-FRACTION", "T-MIDNIGHT", "T-TIME", "T-WEST"}},
		{"lt date-only literal", `p.created_at < '2026-12-26'`, []string{"T-BEFORE", "T-EAST"}},
		{"lte date-only literal is midnight UTC", `p.created_at <= '2026-12-26'`, []string{"T-BEFORE", "T-DATE", "T-EAST", "T-MIDNIGHT"}},
		{"gt rfc3339 boundary instant", `p.created_at > '2026-12-26T00:00:00Z'`, []string{"T-FRACTION", "T-TIME", "T-WEST"}},
		{"lte rfc3339 boundary instant", `p.created_at <= '2026-12-26T00:00:00Z'`, []string{"T-BEFORE", "T-DATE", "T-EAST", "T-MIDNIGHT"}},
		{"fractional second boundary", `p.created_at > '2026-12-26T00:00:00.4Z'`, []string{"T-FRACTION", "T-TIME", "T-WEST"}},
		{"offset literal", `p.created_at >= '2026-12-25T20:00:00-08:00'`, []string{"T-TIME", "T-WEST"}},
		{"equivalent instant in other zone", `p.created_at <= '2026-12-25T11:00:00-09:00' AND p.created_at >= '2026-12-25T20:00:00Z'`, []string{"T-EAST"}},
		{"not keeps unset rows out", `NOT (p.created_at < '2026-12-26')`, []string{"T-DATE", "T-FRACTION", "T-MIDNIGHT", "T-TIME", "T-WEST"}},
	}
	idx := chronologicalIndex()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := `MATCH (p:priority_plan) WHERE ` + tc.where + ` RETURN p.id`
			require.Equal(t, tc.want, sortedColumn(t, idx, query, "p.id"))
		})
	}
}

func TestExecute_TimestampOrderingAgainstPropertyReference(t *testing.T) {
	got := sortedColumn(t, chronologicalIndex(),
		`MATCH (a:priority_plan), (b:priority_plan) WHERE a.id = 'T-EAST' AND a.created_at < b.created_at RETURN b.id AS id`, "id")
	require.Equal(t, []string{"T-BEFORE", "T-DATE", "T-FRACTION", "T-MIDNIGHT", "T-TIME", "T-WEST"}, got)
}

func TestExecute_TimestampOrderingMixedOperands(t *testing.T) {
	idx := traversal.NewGraphIndex()
	idx.AddNode("M-TIME", "goal", map[string]any{"due": time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)})
	idx.AddNode("M-WORD", "goal", map[string]any{"due": "tomorrow"})
	idx.AddNode("M-NUMBER", "goal", map[string]any{"due": 20261226})
	cases := []struct {
		name  string
		where string
		want  []string
	}{
		{"time value never orders against plain word", `g.due < 'zzz'`, []string{"M-WORD"}},
		{"plain word stays lexicographic", `g.due > '2026-12-25'`, []string{"M-TIME", "M-WORD"}},
		{"number never orders against date literal", `g.due >= '2026-01-01' AND g.due <= '2026-12-31'`, []string{"M-TIME"}},
		{"time value against number literal is unknown", `NOT (g.due > 1)`, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := `MATCH (g:goal) WHERE ` + tc.where + ` RETURN g.id`
			require.Equal(t, tc.want, sortedColumn(t, idx, query, "g.id"))
		})
	}
}
