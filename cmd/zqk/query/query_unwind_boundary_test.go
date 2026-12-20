package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// CLI/parser boundaries for UNWIND of list literals
// (BLI-1797666871763636000-f033e55a / PRI-1797666915336790000-73ca464b).

func TestParseZPARQL_UnwindNonListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`UNWIND "alpha" AS x RETURN x;`)
	require.Error(t, err)
}

func TestParseZPARQL_UnwindEmptyListRejected(t *testing.T) {
	_, err := traversal.ParseZPARQL(`UNWIND [] AS x RETURN x;`)
	require.Error(t, err)
}
