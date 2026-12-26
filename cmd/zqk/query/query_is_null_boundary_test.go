package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for IS NULL predicates
// (BLI-1797685771552820000-0575503c / PRI-1797685791717145000-6698d8a0).

func TestParseZPARQL_IsWithoutNullRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS RETURN n.id;`)
	require.Error(t, err)
}
