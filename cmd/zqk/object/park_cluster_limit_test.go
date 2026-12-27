package object

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	testParkSeedsTwo          = "BLI-PARK-LIMIT-001,BLI-PARK-LIMIT-002"
	testParkFlagMaxClusterArg = "--max-cluster"
	testParkFlagConfirmArg    = "--confirm-cluster"
)

func TestParkClusterLimit_StaticFloor_Flags(t *testing.T) {
	t.Parallel()
	cmd := NewParkCmd()
	confirm := cmd.Flags().Lookup(parkFlagConfirmCluster)
	require.NotNil(t, confirm, "NewParkCmd must expose --confirm-cluster")
	require.Equal(t, testParkSpecBoolType, confirm.Value.Type())
	require.Equal(t, "false", confirm.DefValue)
	limit := cmd.Flags().Lookup(parkFlagMaxCluster)
	require.NotNil(t, limit, "NewParkCmd must expose --max-cluster")
	require.Equal(t, "100", limit.DefValue)
}

func setupTwoExploringParkLimitBLIs(t *testing.T) (string, *storage.FileObjectStorage) {
	t.Helper()
	tempDir, provider := setupRequirementsTestStorage(t)
	seedParkTestBLI(t, provider, "BLI-PARK-LIMIT-001", objects.ObjectStatusExploring)
	seedParkTestBLI(t, provider, "BLI-PARK-LIMIT-002", objects.ObjectStatusExploring)
	return tempDir, provider
}

func requireParkLimitBLIStatuses(t *testing.T, provider storage.ObjectStorageProvider, status string) {
	t.Helper()
	require.Equal(t, status, readObjectStatusForParkTest(t, provider, "BLI-PARK-LIMIT-001"))
	require.Equal(t, status, readObjectStatusForParkTest(t, provider, "BLI-PARK-LIMIT-002"))
}

// Dry-run and apply must refuse an oversize cluster identically and leave storage untouched.
func TestParkClusterLimit_RefusesOversizeClusterWithoutConfirm(t *testing.T) {
	tempDir, provider := setupTwoExploringParkLimitBLIs(t)

	for _, extra := range [][]string{{testParkFlagDryRunArg}, nil} {
		args := append([]string{parkOpName, testParkSeedsTwo, testParkFlagToArg, objects.ObjectStatusDeferred, testParkFlagMaxClusterArg, "1"}, extra...)
		_, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON, args...)
		require.Error(t, err, "args %v", args)
		var limitErr *lifecycle.MembraneClusterLimitError
		require.ErrorAs(t, err, &limitErr)
		require.Equal(t, 2, limitErr.Size)
		require.Equal(t, 1, limitErr.Limit)
		require.Contains(t, err.Error(), testParkFlagConfirmArg)
		requireParkLimitBLIStatuses(t, provider, objects.ObjectStatusExploring)
	}
}

func TestParkClusterLimit_ConfirmAdmitsOversizeClusterAndReportsSize(t *testing.T) {
	tempDir, provider := setupTwoExploringParkLimitBLIs(t)

	out, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON,
		parkOpName, testParkSeedsTwo, testParkFlagToArg, objects.ObjectStatusDeferred,
		testParkFlagMaxClusterArg, "1", testParkFlagConfirmArg, testParkFlagFormat, testParkFormatJSON)
	require.NoError(t, err, "confirmed park output: %s", out)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &payload), "output: %s", out)
	require.EqualValues(t, 2, payload[parkFieldClusterSize])
	require.EqualValues(t, 1, payload[parkFieldClusterLimit])
	require.Equal(t, "2 backlog_item", payload[parkFieldBlastRadius])
	require.Contains(t, payload, parkFieldBoundaries)
	requireParkLimitBLIStatuses(t, provider, objects.ObjectStatusDeferred)
}

func TestParkClusterLimit_RejectsNonPositiveMaxCluster(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	seedParkTestBLI(t, provider, "BLI-PARK-LIMIT-001", objects.ObjectStatusExploring)

	for _, limit := range []string{"0", "-3"} {
		_, err := executeObjectCommandWithFormat(t, tempDir, provider, cli.FormatJSON,
			parkOpName, "BLI-PARK-LIMIT-001", testParkFlagToArg, objects.ObjectStatusDeferred,
			testParkFlagMaxClusterArg, limit, testParkFlagDryRunArg)
		require.Error(t, err, "--max-cluster %s", limit)
		require.Contains(t, err.Error(), parkFlagMaxCluster)
	}
	require.Equal(t, objects.ObjectStatusExploring, readObjectStatusForParkTest(t, provider, "BLI-PARK-LIMIT-001"))
}
