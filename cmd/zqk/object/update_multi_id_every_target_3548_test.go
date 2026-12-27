package object

import (
	stdctx "context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// GH #3548: object update A,B --field ... reported success for every ID while the
// first ID kept its old value. Every listed ID must change, and counts must match.
func TestUpdateMultiID_AppliesToEveryListedID_3548(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	cases := []struct {
		name     string
		ids      []string
		repeated bool
	}{
		{name: "comma two ids", ids: []string{"BLI-3548-C2A", "BLI-3548-C2B"}},
		{name: "comma three ids", ids: []string{"BLI-3548-C3A", "BLI-3548-C3B", "BLI-3548-C3C"}},
		{name: "repeated two ids", ids: []string{"BLI-3548-R2A", "BLI-3548-R2B"}, repeated: true},
		{name: "repeated three ids", ids: []string{"BLI-3548-R3A", "BLI-3548-R3B", "BLI-3548-R3C"}, repeated: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range tc.ids {
				storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, plannedBLI(id, "Before "+id), objectStatusPlanned)
			}
			for round, title := range []string{"After first round", "After second round"} {
				argv := []string{"update", strings.Join(tc.ids, ",")}
				if tc.repeated {
					argv = append([]string{"update"}, tc.ids...)
				}
				out, err := executeObjectCommand(t, tempDir, provider, append(argv, "--field", "title="+title)...)
				require.NoError(t, err, "round %d output: %s", round, out)
				assert.Contains(t, out, fmt.Sprintf("success: %d", len(tc.ids)))
				assert.Contains(t, out, "failure: 0")
				for _, id := range tc.ids {
					obj, readErr := provider.Read(stdctx.Background(), secCtx, id)
					require.NoError(t, readErr)
					assert.Equal(t, title, objects.GetString(obj, objects.FieldKeyTitle), "round %d: %s must receive the update", round, id)
				}
			}
		})
	}
}
