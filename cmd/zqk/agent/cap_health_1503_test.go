package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestEvaluateCAPHealth_1503(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 21, 0, 0, 0, time.UTC)

	// Disabled gate never reports stale/warning even when scheduler is down.
	stale, warn := evaluateCAPHealth(false, false, nil, now)
	assert.False(t, stale)
	assert.Empty(t, warn)

	// Armed gate with stopped scheduler flags stale + actionable remediation.
	stale, warn = evaluateCAPHealth(true, false, nil, now)
	assert.True(t, stale)
	assert.Contains(t, warn, "scheduler daemon is not running")
	assert.Contains(t, warn, "daemon recycle")

	// Armed gate with running scheduler and fresh heartbeat (2m ago) is healthy.
	freshHB := map[string]any{"timestamp": now.Add(-2 * time.Minute).Format(time.RFC3339)}
	stale, warn = evaluateCAPHealth(true, true, freshHB, now)
	assert.False(t, stale)
	assert.Empty(t, warn)

	// Armed gate with running scheduler but stale heartbeat (2h ago) flags stale.
	staleHB := map[string]any{"timestamp": now.Add(-2 * time.Hour).Format(time.RFC3339)}
	stale, warn = evaluateCAPHealth(true, true, staleHB, now)
	assert.True(t, stale)
	assert.Contains(t, warn, "CAP heartbeat is stale")
	assert.Contains(t, warn, "daemon status")
}
