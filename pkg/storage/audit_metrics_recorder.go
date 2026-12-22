package storage

import (
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/observability"
)

// getAuditMetricsRecorder gets a metrics recorder for audit operations.
// When no custom recorder is configured, it resolves the process-wide bounded default
// recorder dynamically without mutating c.recorder.
func (c *AuditMetricsCollector) getAuditMetricsRecorder() observability.Recorder {
	c.mu.RLock()
	rec := c.recorder
	c.mu.RUnlock()
	if recorder, ok := rec.(observability.Recorder); ok && recorder != nil {
		return recorder
	}
	return observability.GetDefaultRecorder("storage_audit")
}

// buildAuditEventValidationMetric builds a metric for audit event validation using the builder pattern
func buildAuditEventValidationMetric(success bool) observability.Builder {
	builder := observability.NewBuilder(MetricNameAuditEventValidation).
		WithTags(TagAudit, TagEvent, TagValidation)

	if !success {
		builder = builder.WithError(errfmt.Errorf(ConstAuditAuditEventValidationFailed))
	}
	return builder
}
