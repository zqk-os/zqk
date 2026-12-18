package tui

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

type stubStatePort struct {
	mutations     []JournalMutation
	tsdb          *TSDBTelemetry
	badgePrefix   string
	readMutCalls  int
	readTSDBCalls int
}

func (s *stubStatePort) ReadRecentStreamMutations(_ string, _ int, streamKinds ...string) []JournalMutation {
	s.readMutCalls++
	var out []JournalMutation
	for _, m := range s.mutations {
		for _, k := range streamKinds {
			if m.StreamKind == k {
				out = append(out, m)
				break
			}
		}
	}
	return out
}

func (s *stubStatePort) ReadTSDBTelemetry(_ string, _ time.Duration, _ int) *TSDBTelemetry {
	s.readTSDBCalls++
	return s.tsdb
}

func (s *stubStatePort) FormatEventBadge(changeType string) string {
	if s.badgePrefix != "" {
		return s.badgePrefix + changeType
	}
	return FormatEventBadge(changeType)
}

type stubSwarmPort struct {
	payload map[string]any
	calls   int
}

func (s *stubSwarmPort) BuildSwarmStatus(_ context.Context, _ storage.ObjectStorageProvider, _ *pkgctx.SecurityContext) (map[string]any, error) {
	s.calls++
	return s.payload, nil
}

type stubQAPort struct {
	loadPayload   *QADashboardPayload
	rescanPayload *QADashboardPayload
	loadCalls     int
	rescanCalls   int
}

func (s *stubQAPort) LoadQADashboard(_ context.Context, _ string, _ storage.ObjectStorageProvider) (*QADashboardPayload, error) {
	s.loadCalls++
	return s.loadPayload, nil
}

func (s *stubQAPort) RescanQADashboard(_ context.Context, _ string, _ storage.ObjectStorageProvider) (*QADashboardPayload, error) {
	s.rescanCalls++
	return s.rescanPayload, nil
}

func TestUIModel_DataPortsDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	sp := storage.NewNoopObjectStorage()

	statePort := &stubStatePort{
		mutations: []JournalMutation{
			{ID: "MUT-1", StreamKind: "change_journal_entry", ChangeType: "OBJECT_UPDATE", ObjectRef: "BLI-1"},
			{ID: "AUD-1", StreamKind: "audit_event", ChangeType: "COMMAND_EXECUTION", ObjectRef: "cmd:ui"},
		},
		tsdb: &TSDBTelemetry{TotalPoints: 42},
	}
	swarmPort := &stubSwarmPort{
		payload: map[string]any{"swarm": map[string]any{"throughput_hint": "executing"}},
	}
	qaPort := &stubQAPort{
		loadPayload: &QADashboardPayload{
			TotalTestCases: 1,
			TestCaseOrder:  []string{"TST-1"},
			TestCases: map[string]*TestCaseModel{
				"TST-1": {ID: "TST-1", Title: "Loaded Suite", Status: "active", Lineage: &LineageChain{IsIntact: true}},
			},
		},
		rescanPayload: &QADashboardPayload{
			TotalTestCases: 2,
			TestCaseOrder:  []string{"TST-1", "TST-2"},
			TestCases: map[string]*TestCaseModel{
				"TST-1": {ID: "TST-1", Title: "Loaded Suite", Status: "active", Lineage: &LineageChain{IsIntact: true}},
				"TST-2": {ID: "TST-2", Title: "Rescanned Suite", Status: "passed", Lineage: &LineageChain{IsIntact: true}},
			},
		},
	}

	m := NewUIModelWithPorts(t.TempDir(), "state", DataPorts{
		State: statePort,
		Swarm: swarmPort,
		QA:    qaPort,
	})

	m.RefreshMutations()
	assert.Equal(t, 1, statePort.readMutCalls)
	require.Len(t, m.Mutations, 1)
	assert.Equal(t, "MUT-1", m.Mutations[0].ID)

	m.RefreshAuditEvents()
	assert.Equal(t, 2, statePort.readMutCalls)
	require.Len(t, m.AuditEvents, 1)
	assert.Equal(t, "AUD-1", m.AuditEvents[0].ID)

	m.RefreshMetrics(ctx, sp, sec)
	assert.Equal(t, 1, statePort.readTSDBCalls)
	require.NotNil(t, m.TSDB)
	assert.Equal(t, 42, m.TSDB.TotalPoints)

	m.RefreshSwarm(ctx, sp, sec)
	assert.Equal(t, 1, swarmPort.calls)
	assert.Equal(t, "executing", m.SwarmData["throughput_hint"])

	m.RefreshQA(ctx, sp, sec)
	assert.Equal(t, 1, qaPort.loadCalls)
	assert.Equal(t, 1, m.QASummary.TotalTestCases)

	m.TriggerQARescan()
	assert.Equal(t, 1, qaPort.rescanCalls)
	assert.Equal(t, 2, m.QASummary.TotalTestCases)
}

func TestUIModel_NilPortsFailSafe(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	sp := storage.NewNoopObjectStorage()

	m := NewUIModel(t.TempDir(), "state")
	assert.NotPanics(t, func() {
		m.RefreshMutations()
		m.RefreshAuditEvents()
		m.RefreshMetrics(ctx, sp, sec)
		m.RefreshSwarm(ctx, sp, sec)
		m.RefreshQA(ctx, sp, sec)
		m.TriggerQARescan()
		_ = Render(m)
	})
	assert.Equal(t, "⚡ UPDATE", FormatEventBadge("OBJECT_UPDATE"))
}
