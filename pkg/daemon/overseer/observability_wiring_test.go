package overseer_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/observability"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/cas"
)

func TestSubsystems_EmitIntoDefaultTelemetryRegistryWhenEnabled(t *testing.T) {
	t.Cleanup(observability.ResetDefaultFactoryForTest)
	observability.ResetDefaultFactoryForTest()

	metricsrecording.EnterAllowRecording()
	t.Cleanup(metricsrecording.LeaveAllowRecording)

	// Construct collectors BEFORE toggling default telemetry to verify dynamic resolution
	// (none of them should have cached a stale NoOpRecorder when nil).
	schedMetrics := scheduler.NewDefaultSchedulerMetricsCollector()
	casMetrics := &cas.CASMetrics{}
	auditMetrics := storage.NewAuditMetricsCollector(nil)
	specMetrics := storage.NewSpecMetricsCollector(nil)

	mockProv := provider.NewMockGraphProvider()
	poolIface, err := mockProv.CreatePool(context.Background(), provider.ConnectionConfig{MaxConns: 2})
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := poolIface.Close(); closeErr != nil {
			t.Errorf("close mock pool: %v", closeErr)
		}
	})

	// Disabled-by-default invariant: emitting before EnableDefaultTelemetry retains zero records.
	schedMetrics.RecordJobLoaded("job-disabled", "maintenance", "cron")
	casMetrics.RecordRead(time.Millisecond, nil)
	auditMetrics.RecordAuditEventDuplicate()
	assert.Empty(t, observability.SnapshotAll(), "expected zero retained telemetry while disabled")

	// Enable process-wide default telemetry dynamically and emit across all 5 wired subsystems.
	observability.EnableDefaultTelemetry(true)

	// 1. Scheduler
	schedMetrics.RecordJobLoaded("job-live", "maintenance", "cron")

	// 2. CAS
	casMetrics.RecordRead(2*time.Millisecond, nil)

	// 3. Storage Audit
	auditMetrics.RecordAuditEventDuplicate()

	// 4. Storage Spec (records asynchronously via goroutinelabels)
	specMetrics.RecordFieldOperation(context.Background(), "goal", "title", "update", false, time.Millisecond, true)

	// 5. Graph Provider BasePool
	conn, err := poolIface.GetConnection(context.Background())
	require.NoError(t, err)
	require.NoError(t, poolIface.ReturnConnection(conn))

	// Wait deterministically for async spec recorder while verifying all 5 subsystems landed.
	require.Eventually(t, func() bool {
		snap := observability.SnapshotAll()
		return len(snap["scheduler"]) > 0 &&
			len(snap["cas"]) > 0 &&
			len(snap["storage_audit"]) > 0 &&
			len(snap["storage_spec"]) > 0 &&
			len(snap["graph_pool"]) > 0
	}, 3*time.Second, 10*time.Millisecond, "expected live telemetry from all 5 wired subsystems")

	snap := observability.SnapshotAll()
	assert.NotEmpty(t, snap["scheduler"])
	assert.NotEmpty(t, snap["cas"])
	assert.NotEmpty(t, snap["storage_audit"])
	assert.NotEmpty(t, snap["storage_spec"])
	assert.NotEmpty(t, snap["graph_pool"])
}
