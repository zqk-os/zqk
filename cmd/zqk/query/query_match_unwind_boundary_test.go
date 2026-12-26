package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for MATCH then UNWIND
// (BLI-1797677376334042000-875e51f2 / PRI-1797677408014206000-c438c359).

func TestParseZPARQL_MatchThenUnwindNonListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND "alpha" AS x RETURN x;`)
	require.Error(t, err)
}

func TestParseZPARQL_MatchThenUnwindEmptyListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (g:goal) UNWIND [] AS x RETURN x;`)
	require.Error(t, err)
}
