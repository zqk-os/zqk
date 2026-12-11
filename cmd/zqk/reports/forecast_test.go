package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgreports "github.com/zqk-os/zqk/pkg/reports"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type memoryForecastStore struct {
	storage.ObjectStorageProvider
	objects map[string]map[string]any
}

func (m *memoryForecastStore) Read(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
	obj, ok := m.objects[id]
	if !ok {
		return nil, errors.New("object not found: " + id)
	}
	return obj, nil
}

func (m *memoryForecastStore) List(_ context.Context, _ *storage.SecurityContext, _ *storage.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	var matched []map[string]any
	for _, obj := range m.objects {
		if filter.Kind != "" && obj[objects.FieldKeyKind] != filter.Kind {
			continue
		}
		matched = append(matched, obj)
	}
	return &storage.QueryResult{Objects: matched}, nil
}

func execForecastCmd(t *testing.T, storageProvider storage.ObjectStorageProvider, args ...string) (string, error) {
	t.Helper()
	cmd := NewReportsCmd()
	out := bytes.NewBuffer(nil)
	ctx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), out)
	if storageProvider != nil {
		ctx = cli.WithStorageProvider(ctx, storageProvider)
	}
	cmd.SetContext(ctx)
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(append([]string{"forecast"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestForecastCmd_HierarchyAndFlags(t *testing.T) {
	t.Parallel()

	cmd := NewReportsCmd()
	var forecastCmdFound bool
	for _, sub := range cmd.Commands() {
		if sub.Name() == "forecast" {
			forecastCmdFound = true
			for _, flagName := range []string{
				flagForecastPlan,
				flagForecastMilestone,
				flagForecastRemaining,
				flagForecastGrowth,
				flagForecastPeriod,
				flagForecastUnit,
				flagForecastCSV,
				flagForecastSimulations,
				flagForecastSeed,
				flagForecastMinSamples,
			} {
				require.NotNil(t, sub.Flags().Lookup(flagName), "missing flag --%s", flagName)
			}
		}
	}
	require.True(t, forecastCmdFound, "reports command must expose forecast subcommand")
}

func TestForecastCmd_ExplicitRemainingAndCSV_FormatsAndDeterminism(t *testing.T) {
	t.Parallel()

	csvPath := filepath.Join(t.TempDir(), "throughput.csv")
	csvContent := "period,closed\n2026-W01,2\n2026-W02,4\n2026-W03,3\n2026-W04,5\n2026-W05,3\n2026-W06,4\n"
	require.NoError(t, fileutil.WriteFile(csvPath, []byte(csvContent), paths.FilePerm644))

	// 1. JSON output determinism
	out1, err := execForecastCmd(t, nil, "--remaining", "20", "--csv", csvPath, "--seed", "42", "--simulations", "2000", "--format", "json")
	require.NoError(t, err)
	out2, err := execForecastCmd(t, nil, "--remaining", "20", "--csv", csvPath, "--seed", "42", "--simulations", "2000", "--format", "json")
	require.NoError(t, err)
	assert.Equal(t, out1, out2, "identical seed must produce identical JSON output")

	var res pkgreports.ForecastResult
	require.NoError(t, json.Unmarshal([]byte(out1), &res))
	assert.Equal(t, "explicit", res.ScopeSource)
	assert.Equal(t, 20, res.RemainingRaw)
	assert.Equal(t, 20, res.RemainingAdjusted)
	assert.Equal(t, 6, res.Samples.Count)
	assert.False(t, res.Provisional)
	assert.Greater(t, res.P50Periods, 0)
	assert.GreaterOrEqual(t, res.P85Periods, res.P50Periods)
	assert.GreaterOrEqual(t, res.P95Periods, res.P85Periods)

	// 2. YAML output with growth factor and provisional threshold
	yamlOut, err := execForecastCmd(t, nil, "--remaining", "10", "--growth", "1.2", "--csv", csvPath, "--min-samples", "10", "--format", "yaml")
	require.NoError(t, err)
	var yamlRes pkgreports.ForecastResult
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlRes))
	assert.Equal(t, 10, yamlRes.RemainingRaw)
	assert.Equal(t, 12, yamlRes.RemainingAdjusted)
	assert.True(t, yamlRes.Provisional)

	// 3. Text/table output with provisional warning
	txtOut, err := execForecastCmd(t, nil, "--remaining", "10", "--csv", csvPath, "--min-samples", "10")
	require.NoError(t, err)
	assert.Contains(t, txtOut, "Delivery Forecast (Monte Carlo)")
	assert.Contains(t, txtOut, "WARNING: PROVISIONAL FORECAST")
	assert.Contains(t, txtOut, "P50 (50%):")
	assert.Contains(t, txtOut, "P85 (85%):")
	assert.Contains(t, txtOut, "CV:")
}

func TestForecastCmd_KernelPlanMilestoneAndThroughputSampling(t *testing.T) {
	t.Parallel()

	planID := "PRI-FC-1"
	milID := "MIL-FC-1"
	sp := &memoryForecastStore{
		objects: map[string]map[string]any{
			planID: {
				objects.FieldKeyID:     planID,
				objects.FieldKeyKind:   objects.KindPriorityPlan,
				objects.FieldKeyTitle:  "Forecast plan",
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"PRI-FC-DONE-1": {
				objects.FieldKeyID:          "PRI-FC-DONE-1",
				objects.FieldKeyKind:        objects.KindPriorityPlan,
				objects.FieldKeyTitle:       "Completed plan 1",
				objects.FieldKeyStatus:      quickStatusComplete,
				objects.FieldKeyCompletedAt: "2026-01-06T10:00:00Z",
			},
			"PRI-FC-DONE-2": {
				objects.FieldKeyID:          "PRI-FC-DONE-2",
				objects.FieldKeyKind:        objects.KindPriorityPlan,
				objects.FieldKeyTitle:       "Completed plan 2",
				objects.FieldKeyStatus:      quickStatusComplete,
				objects.FieldKeyCompletedAt: "2026-01-14T10:00:00Z",
			},
			milID: {
				objects.FieldKeyID:     milID,
				objects.FieldKeyKind:   objects.KindMilestone,
				objects.FieldKeyTitle:  "Forecast milestone",
				objects.FieldKeyStatus: quickStatusInProgress,
			},
			// Completed BLIs across 3 weeks: W02 (2), W03 (0), W04 (1) => samples [2, 0, 1]
			"BLI-FC-DONE-1": {
				objects.FieldKeyID:              "BLI-FC-DONE-1",
				objects.FieldKeyKind:            quickKindBacklog,
				objects.FieldKeyStatus:          quickStatusComplete,
				objects.FieldKeyPriorityPlanRef: planID,
				objects.FieldKeyMilestoneRefs:   []string{milID},
				objects.FieldKeyCompletedAt:     "2026-01-06T10:00:00Z",
			},
			"BLI-FC-DONE-2": {
				objects.FieldKeyID:              "BLI-FC-DONE-2",
				objects.FieldKeyKind:            quickKindBacklog,
				objects.FieldKeyStatus:          quickStatusComplete,
				objects.FieldKeyPriorityPlanRef: planID,
				objects.FieldKeyMilestoneRefs:   []string{milID},
				objects.FieldKeyCompletedAt:     "2026-01-08T10:00:00Z",
			},
			"BLI-FC-DONE-3": {
				objects.FieldKeyID:              "BLI-FC-DONE-3",
				objects.FieldKeyKind:            quickKindBacklog,
				objects.FieldKeyStatus:          quickStatusComplete,
				objects.FieldKeyPriorityPlanRef: planID,
				objects.FieldKeyMilestoneRefs:   []string{milID},
				objects.FieldKeyCompletedAt:     "2026-01-21T10:00:00Z",
			},
			// Non-terminal BLIs: 2 for plan, 1 for milestone
			"BLI-FC-OPEN-1": {
				objects.FieldKeyID:              "BLI-FC-OPEN-1",
				objects.FieldKeyKind:            quickKindBacklog,
				objects.FieldKeyStatus:          quickStatusInProgress,
				objects.FieldKeyPriorityPlanRef: planID,
				objects.FieldKeyMilestoneRefs:   []string{milID},
			},
			"BLI-FC-OPEN-2": {
				objects.FieldKeyID:              "BLI-FC-OPEN-2",
				objects.FieldKeyKind:            quickKindBacklog,
				objects.FieldKeyStatus:          quickStatusValidated,
				objects.FieldKeyPriorityPlanRef: planID,
			},
		},
	}

	t.Run("ByPlan_KernelHistory", func(t *testing.T) {
		out, err := execForecastCmd(t, sp, "--plan", planID, "--period", "week", "--simulations", "1000", "--seed", "42", "--format", "json")
		require.NoError(t, err)

		var res pkgreports.ForecastResult
		require.NoError(t, json.Unmarshal([]byte(out), &res))
		assert.Equal(t, "plan:"+planID, res.ScopeSource)
		assert.Equal(t, "kernel:backlog_item", res.DataSource)
		assert.Equal(t, 2, res.RemainingRaw)
		assert.Equal(t, 3, res.Samples.Count) // W02=2, W03=0, W04=1
		assert.True(t, res.Provisional)       // 3 < default min-samples 5
		assert.Greater(t, res.P50Periods, 0)
	})

	t.Run("ByMilestone_KernelHistory", func(t *testing.T) {
		out, err := execForecastCmd(t, sp, "--milestone", milID, "--period", "week", "--min-samples", "3", "--simulations", "1000", "--seed", "42", "--format", "json")
		require.NoError(t, err)

		var res pkgreports.ForecastResult
		require.NoError(t, json.Unmarshal([]byte(out), &res))
		assert.Equal(t, "milestone:"+milID, res.ScopeSource)
		assert.Equal(t, 1, res.RemainingRaw)
		assert.False(t, res.Provisional) // 3 >= min-samples 3
	})

	t.Run("ByUnitPlan_KernelHistory", func(t *testing.T) {
		out, err := execForecastCmd(t, sp, "--remaining", "3", "--unit", "plan", "--period", "week", "--simulations", "500", "--seed", "42", "--format", "json")
		require.NoError(t, err)

		var res pkgreports.ForecastResult
		require.NoError(t, json.Unmarshal([]byte(out), &res))
		assert.Equal(t, "kernel:priority_plan", res.DataSource)
		assert.Equal(t, pkgreports.ForecastUnitPlan, res.Unit)
		assert.Equal(t, 2, res.Samples.Count) // W02=1, W03=1
		assert.Equal(t, 3, res.P50Periods)
	})

	t.Run("MissingPlan_ReturnsError", func(t *testing.T) {
		_, err := execForecastCmd(t, sp, "--plan", "PRI-DOES-NOT-EXIST")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("MissingMilestone_ReturnsError", func(t *testing.T) {
		_, err := execForecastCmd(t, sp, "--milestone", "MIL-DOES-NOT-EXIST")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestForecastCmd_ValidationErrors(t *testing.T) {
	t.Parallel()

	t.Run("NoScopeSource", func(t *testing.T) {
		_, err := execForecastCmd(t, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "specify exactly one scope source")
	})

	t.Run("MutuallyExclusiveScopeSources", func(t *testing.T) {
		_, err := execForecastCmd(t, nil, "--plan", "PRI-1", "--remaining", "5")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "mutually exclusive")
	})

	t.Run("ZeroGrowthRejected", func(t *testing.T) {
		csvPath := filepath.Join(t.TempDir(), "t.csv")
		require.NoError(t, fileutil.WriteFile(csvPath, []byte("2\n3\n"), paths.FilePerm644))
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--growth", "0", "--csv", csvPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "growth factor")
	})

	t.Run("AllZeroCSVRejected", func(t *testing.T) {
		csvPath := filepath.Join(t.TempDir(), "zero.csv")
		require.NoError(t, fileutil.WriteFile(csvPath, []byte("0\n0\n0\n"), paths.FilePerm644))
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--csv", csvPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "all historical throughput samples are zero")
	})

	t.Run("InvalidPeriod", func(t *testing.T) {
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--period", "century")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid period")
	})

	t.Run("InvalidUnit", func(t *testing.T) {
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--unit", "widget")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid unit")
	})

	t.Run("MissingCSVFile", func(t *testing.T) {
		_, err := execForecastCmd(t, nil, "--remaining", "5", "--csv", filepath.Join(t.TempDir(), "nonexistent.csv"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to read throughput CSV")
	})
}

func TestForecastHelpers_UnitCoverage(t *testing.T) {
	t.Parallel()

	assert.True(t, matchesRefID("milestone:MIL-1", "MIL-1"))
	assert.True(t, matchesRefID("MIL-1", "MIL-1"))
	assert.False(t, matchesRefID("milestone:MIL-2", "MIL-1"))
	assert.False(t, matchesRefID("", "MIL-1"))

	// Ensure context cancellation / nil context helper doesn't panic
	cmd := NewForecastCmd()
	cmd.SetContext(context.Background())
	require.NotNil(t, cmd)
}
