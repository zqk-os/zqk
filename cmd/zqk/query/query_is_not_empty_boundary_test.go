package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for IS NOT EMPTY predicates
// (BLI-1797716527147603000-94fca3ee / PRI-1797716533384704000-2b99089a).

func TestParseZPARQL_IsNotEmptyMissingOperandRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS NOT RETURN g.id;`)
	require.Error(t, err)
}

func TestParseZPARQL_IsNotEmptyTrailingGarbageRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) WHERE g.note IS NOT EMPTY EXTRA RETURN g.id;`)
	require.Error(t, err)
}
