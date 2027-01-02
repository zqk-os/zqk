package scheduler

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

// auditAggregationWindow represents a time range [start, end] covered by an
// audit_aggregation_metric summary for audit_event records, along with the
// optional set of event IDs that the metric actually counted.
type auditAggregationWindow struct {
	start         time.Time
	end           time.Time
	countedIDs    map[string]struct{}
	hasCountedIDs bool
}

// auditAggregationCoverage holds all verified audit_aggregation_metric windows.
// An audit_event may only be archived or deleted by retention/cleanup when a
// window covers its created_at timestamp AND (when tracked) its ID was counted.
type auditAggregationCoverage []auditAggregationWindow

func unixFloatToTime(secF float64) (time.Time, bool) {
	if math.IsNaN(secF) || math.IsInf(secF, 0) {
		return time.Time{}, false
	}
	sec := int64(secF)
	nsec := int64((secF - float64(sec)) * 1e9)
	return time.Unix(sec, nsec).UTC(), true
}

func parseAuditCoverageTimestamp(raw any) (time.Time, bool) {
	if raw == nil {
		return time.Time{}, false
	}
	switch v := raw.(type) {
	case time.Time:
		if v.IsZero() {
			return time.Time{}, false
		}
		return v.UTC(), true
	case int:
		return time.Unix(int64(v), 0).UTC(), true
	case int64:
		return time.Unix(v, 0).UTC(), true
	case int32:
		return time.Unix(int64(v), 0).UTC(), true
	case uint:
		if uint64(v) > math.MaxInt64 {
			return time.Time{}, false
		}
		return time.Unix(int64(v), 0).UTC(), true
	case uint64:
		if v > math.MaxInt64 {
			return time.Time{}, false
		}
		return time.Unix(int64(v), 0).UTC(), true
	case float64:
		return unixFloatToTime(v)
	case float32:
		return unixFloatToTime(float64(v))
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return time.Unix(i, 0).UTC(), true
		}
		if f, err := v.Float64(); err == nil {
			return unixFloatToTime(f)
		}
		return time.Time{}, false
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == emptyValue {
			return time.Time{}, false
		}
		if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
			return parsed.UTC(), true
		}
		if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
			return parsed.UTC(), true
		}
		if sec, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return time.Unix(sec, 0).UTC(), true
		}
		if secF, err := strconv.ParseFloat(trimmed, 64); err == nil {
			return unixFloatToTime(secF)
		}
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

func extractMetricEventCount(metric map[string]any) (int, bool) {
	raw, exists := metric[objects.FieldKeyEventCount]
	if !exists || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func extractCountedEventIDSet(metric map[string]any) (map[string]struct{}, bool) {
	raw, exists := metric[objects.FieldKeyAggregatedEventIDs]
	if !exists || raw == nil {
		return nil, false
	}
	var ranges []string
	switch v := raw.(type) {
	case []string:
		ranges = v
	case []any:
		ranges = make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
				ranges = append(ranges, s)
			}
		}
	default:
		return nil, false
	}
	if len(ranges) == 0 {
		return map[string]struct{}{}, true
	}
	expanded := storagepkg.ExpandIDRanges(ranges)
	set := make(map[string]struct{}, len(expanded))
	for _, id := range expanded {
		if id != emptyValue {
			set[id] = struct{}{}
		}
	}
	return set, true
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
		start, okStart := parseAuditCoverageTimestamp(metric[objects.FieldKeyAggregationWindowStart])
		end, okEnd := parseAuditCoverageTimestamp(metric[objects.FieldKeyAggregationWindowEnd])
		if !okStart || !okEnd || end.Before(start) {
			continue
		}
		if eventCount, hasCount := extractMetricEventCount(metric); hasCount && eventCount <= 0 {
			continue
		}
		countedIDs, hasCountedIDs := extractCountedEventIDSet(metric)
		if hasCountedIDs && len(countedIDs) == 0 {
			continue
		}
		windows = append(windows, auditAggregationWindow{
			start:         start,
			end:           end,
			countedIDs:    countedIDs,
			hasCountedIDs: hasCountedIDs,
		})
	}
	return windows, true
}

func (w auditAggregationWindow) coversTime(ts time.Time) bool {
	utc := ts.UTC()
	return !utc.Before(w.start) && !utc.After(w.end)
}

func (c auditAggregationCoverage) coversObject(obj map[string]any) bool {
	if len(c) == 0 || obj == nil {
		return false
	}
	createdAt, ok := parseAuditCoverageTimestamp(obj[objects.FieldKeyCreatedAt])
	if !ok {
		return false
	}
	id := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID))
	for _, w := range c {
		if !w.coversTime(createdAt) {
			continue
		}
		if !w.hasCountedIDs {
			return true
		}
		if id != emptyValue {
			if _, counted := w.countedIDs[id]; counted {
				return true
			}
		}
	}
	return false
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
