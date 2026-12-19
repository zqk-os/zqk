package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for STARTS WITH predicates
// (BLI-1797669018658985000-96a8f14c / PRI-1797669063203311000-d0990df0).

func TestParseZPARQL_StartsWithNonStringPrefixRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`MATCH (n) WHERE n.id STARTS WITH 1 RETURN n.id;`)
	require.Error(t, err)
}
