package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for CONTAINS fail-closed operands
// (BLI-1797686103232527000-0ccd338d / PRI-1797686119591797000-d2bd8a57).

func TestParseZPARQL_ContainsNonStringSubstringRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id CONTAINS 1 RETURN n.id;`)
	require.Error(t, err)
}
