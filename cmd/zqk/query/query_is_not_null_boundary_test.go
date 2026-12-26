package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for IS NOT NULL predicates
// (BLI-1797692721372756000-179a1431 / PRI-1797692735741844000-15522d6c).

func TestParseZPARQL_IsNotWithoutNullRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.note IS NOT RETURN n.id;`)
	require.Error(t, err)
}
