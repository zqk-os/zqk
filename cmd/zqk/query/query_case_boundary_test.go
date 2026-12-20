package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for CASE WHEN projections
// (BLI-1797677193229944000-b651bb03 / PRI-1797677231561323000-22e61ef6).

func TestParseZPARQL_CaseMissingWhenRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) RETURN CASE n.id THEN "goal" END AS kind;`)
	require.Error(t, err)
}
