package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for regex predicates
// (BLI-1797700639212623000-0966dc48 / PRI-1797700645684726000-700dd396).

func TestParseZPARQL_RegexCLIBoundaries(t *testing.T) {
	t.Run("non string operand rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id =~ 1 RETURN n.id;`)
		require.Error(t, err)
	})
	t.Run("missing pattern rejected", func(t *testing.T) {
		_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id =~ RETURN n.id;`)
		require.Error(t, err)
	})
}
