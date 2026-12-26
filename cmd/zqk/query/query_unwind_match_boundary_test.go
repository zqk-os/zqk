package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for UNWIND then MATCH
// (BLI-1797708672324834000-c670ca2e / PRI-1797708678707351000-74c12934).

func TestParseZPARQL_UnwindThenMatchNonListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`UNWIND "alpha" AS x MATCH (g:goal) RETURN x;`)
	require.Error(t, err)
}

func TestParseZPARQL_UnwindThenMatchEmptyListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`UNWIND [] AS x MATCH (g:goal) RETURN x;`)
	require.Error(t, err)
}
