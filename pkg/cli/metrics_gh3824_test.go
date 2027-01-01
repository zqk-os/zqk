package cli

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingMetricsStore struct {
	mu      sync.Mutex
	metrics []*CommandMetric
}

func (s *recordingMetricsStore) RecordCommandExecution(m *CommandMetric) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metrics = append(s.metrics, m)
	return nil
}

func (s *recordingMetricsStore) GetCommandMetrics(string) (*CommandMetrics, error) { return nil, nil }
func (s *recordingMetricsStore) GetAllMetrics() (map[string]*CommandMetrics, error) {
	return map[string]*CommandMetrics{}, nil
}
func (s *recordingMetricsStore) GetMetricsForDate(string) (map[string]*CommandMetrics, error) {
	return map[string]*CommandMetrics{}, nil
}
func (s *recordingMetricsStore) GetAllTimeMetrics() (map[string]*CommandMetrics, error) {
	return map[string]*CommandMetrics{}, nil
}
func (s *recordingMetricsStore) GetMetricsSince(time.Duration) (map[string]*CommandMetrics, error) {
	return map[string]*CommandMetrics{}, nil
}
func (s *recordingMetricsStore) PruneOldMetrics(int) error { return nil }

func (s *recordingMetricsStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.metrics)
}

func TestTimeoutHook_SkipsDurationMetricsForLongRunningServerCommands(t *testing.T) {
	store := &recordingMetricsStore{}
	hook := NewTimeoutHook()
	hook.SetMetricsStore(store)

	for _, tc := range []struct {
		cmd  string
		args []string
	}{
		{"feed serve", []string{"feed", "serve", "--timeout", "1s"}},
		{"agent feed serve", []string{"agent", "feed", "serve", "--timeout", "1s"}},
		{"mcp serve", []string{"mcp", "serve"}},
	} {
		err := hook.WrapCommandWithContext(context.Background(), tc.cmd, tc.args, nil, func(context.Context) error {
			return nil
		})
		require.NoError(t, err)
	}
	hook.wg.Wait()
	assert.Equal(t, 0, store.count(), "server commands must not record duration metrics")

	err := hook.WrapCommandWithContext(context.Background(), "object list", []string{"object", "list"}, nil, func(context.Context) error {
		return nil
	})
	require.NoError(t, err)
	hook.wg.Wait()
	assert.Equal(t, 1, store.count(), "normal commands must still record duration metrics")
}

func TestMetricsAnalyzer_ExcludesLongRunningServerCommands(t *testing.T) {
	store, err := NewFileMetricsStore(filepath.Join(t.TempDir(), "command_metrics.json"))
	require.NoError(t, err)

	for i := 0; i < 4; i++ {
		require.NoError(t, store.RecordCommandExecution(&CommandMetric{
			Command:       "feed serve",
			NormalizedCmd: "feed serve",
			Duration:      4 * time.Hour,
			Success:       true,
		}))
		require.NoError(t, store.RecordCommandExecution(&CommandMetric{
			Command:       "object list",
			NormalizedCmd: "object list",
			Duration:      50 * time.Millisecond,
			Success:       true,
		}))
	}

	analysis, err := NewMetricsAnalyzer(store).Analyze()
	require.NoError(t, err)
	for _, slow := range analysis.SlowCommands {
		assert.NotEqual(t, "feed serve", slow.Command)
	}
}
