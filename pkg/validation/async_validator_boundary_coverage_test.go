package validation

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestSemaphoreFullShouldWarn_Boundaries(t *testing.T) {
	t.Parallel()

	assert.False(t, semaphoreFullShouldWarn(0, 10))
	assert.False(t, semaphoreFullShouldWarn(-1, 5))
	assert.False(t, semaphoreFullShouldWarn(10, 9))
	assert.True(t, semaphoreFullShouldWarn(10, 10))
	assert.True(t, semaphoreFullShouldWarn(10, 12))
}

func TestNoopAsyncValidatorShutdownMetrics(t *testing.T) {
	t.Parallel()

	var m noopAsyncValidatorShutdownMetrics
	m.RecordStage(context.Background(), "kind", "stage", time.Millisecond, nil)
	m.RecordStageWithBuckets(context.Background(), "kind", "stage", time.Millisecond, nil, map[string]string{"k": "v"})
}

func TestAsyncValidatorConfig_ApplyDefaults_ZeroValues(t *testing.T) {
	t.Parallel()

	cfg := &AsyncValidatorConfig{}
	cfg.applyDefaults()
	def := DefaultAsyncValidatorConfig()
	assert.Equal(t, def.WorkerStopTimeout, cfg.WorkerStopTimeout)
	assert.Equal(t, def.CacheSaveTimeout, cfg.CacheSaveTimeout)
	assert.Equal(t, def.ProgressChannelSize, cfg.ProgressChannelSize)
}

func TestHasNonEmptyCriteriaEvidence_AllValueTypes(t *testing.T) {
	t.Parallel()

	assert.False(t, hasNonEmptyCriteriaEvidence(nil))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{}))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: nil}))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: "   "}))
	assert.True(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: "verified output"}))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: map[string]any{}}))
	assert.True(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: map[string]any{"proof": "ok"}}))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: []any{}}))
	assert.True(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: []any{"item"}}))
	assert.False(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: []string{}}))
	assert.True(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: []string{"log"}}))
	assert.True(t, hasNonEmptyCriteriaEvidence(map[string]any{objects.FieldKeyEvidence: 42}))
}

func TestAsyncValidator_SendProgressAndInvalidateBlockingRefs(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	av := &AsyncValidator{
		ctx:          ctx,
		progressChan: make(chan ValidationProgress, 1),
		stateCache:   NewValidationStateCache(t.TempDir(), time.Minute),
	}

	// Fast path succeeds without blocking
	require.True(t, av.sendProgress(ValidationProgress{CurrentObject: "BLI-1", Status: "completed"}))

	// Channel full + context cancelled returns false promptly
	cancel()
	require.False(t, av.sendProgress(ValidationProgress{CurrentObject: "BLI-2", Status: "completed"}))

	// Closed progress channel returns false
	av.progressClosed = true
	require.False(t, av.sendProgress(ValidationProgress{CurrentObject: "BLI-3", Status: "completed"}))

	// InvalidateBlockingReferenceIssues on empty cache returns 0
	assert.Equal(t, 0, av.InvalidateBlockingReferenceIssues())
}
