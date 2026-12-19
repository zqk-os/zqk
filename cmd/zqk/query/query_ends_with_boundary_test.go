package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for ENDS WITH predicates
// (BLI-1797677392806691000-5873a3b0 / PRI-1797677409661756000-3be799f6).

func TestParseZPARQL_EndsWithNonStringSuffixRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id ENDS WITH 1 RETURN n.id;`)
	require.Error(t, err)
}
