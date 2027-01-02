package scheduler

import (
	"context"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// auditAggregationWindow represents a time range [start, end] covered by an
// audit_aggregation_metric summary for audit_event records.
type auditAggregationWindow struct {
	start time.Time
	end   time.Time
}

// auditAggregationCoverage holds all verified audit_aggregation_metric windows.
// An audit_event may only be archived or deleted by retention/cleanup when at
// least one window covers its created_at timestamp.
type auditAggregationCoverage []auditAggregationWindow

func parseAuditCoverageTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return time.Time{}, false
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC(), true
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC(), true
	}
	return time.Time{}, false
}

// loadAuditAggregationCoverage lists audit_aggregation_metric objects and extracts
// windows covering audit_event records. Fails closed (returns nil, false) on any
// storage or context error so unverified audit_events are never deleted.
func loadAuditAggregationCoverage(
	ctx context.Context,
	sp storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	storageCtx *pkgctx.StorageContext,
) (auditAggregationCoverage, bool) {
	if sp == nil || secCtx == nil {
		return nil, false
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, false
	}
	res, err := sp.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{
		Kind: objects.KindAuditAggregationMetric,
	})
	if err != nil || res == nil {
		return nil, false
	}
	var windows auditAggregationCoverage
	for _, metric := range res.Objects {
		if metric == nil {
			continue
		}
		source := strings.TrimSpace(objects.GetString(metric, objects.FieldKeySource))
		if source == storagepkg.ChangeJournalAggregationMetricSource {
			// Change journal aggregation metrics summarize change_journal_entry, not audit_event.
			continue
		}
		start, okStart := parseAuditCoverageTimestamp(objects.GetString(metric, objects.FieldKeyAggregationWindowStart))
		end, okEnd := parseAuditCoverageTimestamp(objects.GetString(metric, objects.FieldKeyAggregationWindowEnd))
		if !okStart || !okEnd || end.Before(start) {
			continue
		}
		windows = append(windows, auditAggregationWindow{start: start, end: end})
	}
	return windows, true
}

func (c auditAggregationCoverage) coversTime(ts time.Time) bool {
	utc := ts.UTC()
	for _, w := range c {
		if !utc.Before(w.start) && !utc.After(w.end) {
			return true
		}
	}
	return false
}

func (c auditAggregationCoverage) coversObject(obj map[string]any) bool {
	if len(c) == 0 || obj == nil {
		return false
	}
	createdAt, ok := parseAuditCoverageTimestamp(objects.GetString(obj, objects.FieldKeyCreatedAt))
	if !ok {
		return false
	}
	return c.coversTime(createdAt)
}

func (c auditAggregationCoverage) filterObjects(objs []map[string]any) []map[string]any {
	if len(c) == 0 || len(objs) == 0 {
		return nil
	}
	filtered := make([]map[string]any, 0, len(objs))
	for _, obj := range objs {
		if c.coversObject(obj) {
			filtered = append(filtered, obj)
		}
	}
	return filtered
}

func (c auditAggregationCoverage) filterIDs(
	ctx context.Context,
	sp storagepkg.ObjectStorageProvider,
	secCtx *pkgctx.SecurityContext,
	ids []string,
) []string {
	if len(c) == 0 || sp == nil || secCtx == nil || len(ids) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(ids))
	for _, id := range ids {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		obj, err := sp.Read(ctx, secCtx, id)
		if err == nil && c.coversObject(obj) {
			filtered = append(filtered, id)
		}
	}
	return filtered
}
