package audit

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	EventTypeCountKeyAggregated = "aggregated"
	MergeKeyEventCount          = "event_count"
	MergeKeyEventTypeCounts     = "event_type_counts"
	MergeKeyStatusCounts        = "status_counts"
	MergeKeyObjectKindCounts    = "object_kind_counts"
	MergeKeyOperationCounts     = "operation_counts"
	MergeKeyAggregatedEventIDs  = "aggregated_event_ids"
	MergeKeyCollectionCount     = "collection_count"
	MergeKeyLastSeen            = "last_seen"
	MergeKeyErrorEventCount     = "error_event_count"
	MergeKeyErrorRate           = "error_rate"
	MergeKeyTitle               = "title"
	TitleFmt                    = "Audit Event Aggregation: %d events from %s to %s"
	Prefix                      = "AUD-"
	RangeSeparator              = ".."
)

// ErrorStatuses are counted as errors for error_rate.
var ErrorStatuses = map[string]struct{}{
	objects.FieldKeyFailed: {},
	"reverted":             {},
	"error":                {},
}

func IsErrorStatus(status string) bool {
	_, ok := ErrorStatuses[strings.TrimSpace(strings.ToLower(status))]
	return ok
}

func MapFromAnyToInt(m map[string]any) map[string]int {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = IntFromAny(v)
	}
	return out
}

func IntFromAny(v any) int {
	if v == nil {
		return 0
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

func MapIntToAny(m map[string]int) map[string]any {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func intMapFromAny(v any) map[string]int {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]int); ok {
		return m
	}
	if m, ok := v.(map[string]any); ok {
		return MapFromAnyToInt(m)
	}
	return nil
}

func stringSliceFromAny(v any) []string {
	if v == nil {
		return nil
	}
	if sl, ok := v.([]string); ok {
		return sl
	}
	if sl, ok := v.([]any); ok {
		out := make([]string, 0, len(sl))
		for _, item := range sl {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// mergeIntCountMapField sums integer map counts stored under key across metric1 and metric2 into merged.
func mergeIntCountMapField(merged, metric1, metric2 map[string]any, key string) {
	counts1 := intMapFromAny(metric1[key])
	counts2 := intMapFromAny(metric2[key])
	if counts1 == nil && counts2 == nil {
		return
	}
	merged[key] = MapIntToAny(MergeIntMaps(counts1, counts2))
}

func mergeEventAndStatusCounts(merged, metric1, metric2 map[string]any, totalEvents int) {
	typeCounts1Any, _ := metric1[MergeKeyEventTypeCounts].(map[string]any)
	typeCounts2Any, _ := metric2[MergeKeyEventTypeCounts].(map[string]any)
	mergedTypeCounts := MergeIntMaps(MapFromAnyToInt(typeCounts1Any), MapFromAnyToInt(typeCounts2Any))
	if len(mergedTypeCounts) == 0 {
		mergedTypeCounts[EventTypeCountKeyAggregated] = totalEvents
	}
	merged[MergeKeyEventTypeCounts] = MapIntToAny(mergedTypeCounts)

	statusCounts1Any, _ := metric1[MergeKeyStatusCounts].(map[string]any)
	statusCounts2Any, _ := metric2[MergeKeyStatusCounts].(map[string]any)
	statusCounts1 := MapFromAnyToInt(statusCounts1Any)
	statusCounts2 := MapFromAnyToInt(statusCounts2Any)
	if statusCounts1 != nil || statusCounts2 != nil {
		merged[MergeKeyStatusCounts] = MapIntToAny(MergeIntMaps(statusCounts1, statusCounts2))
	}
}

func mergeAggregatedIDsAndWindow(prefix, separator string, merged, metric1, metric2 map[string]any) {
	ids1 := stringSliceFromAny(metric1[MergeKeyAggregatedEventIDs])
	ids2 := stringSliceFromAny(metric2[MergeKeyAggregatedEventIDs])
	expandedIDs := ExpandIDRanges(prefix, separator, slices.Concat(ids1, ids2))
	eventsForCompression := make([]map[string]any, len(expandedIDs))
	for i, id := range expandedIDs {
		eventsForCompression[i] = map[string]any{objects.FieldKeyID: id}
	}
	merged[MergeKeyAggregatedEventIDs] = CompressEventIDs(prefix, separator, eventsForCompression)

	collectionCount1 := IntFromAny(metric1[MergeKeyCollectionCount])
	collectionCount2 := IntFromAny(metric2[MergeKeyCollectionCount])
	merged[MergeKeyCollectionCount] = collectionCount1 + collectionCount2

	firstSeen1, _ := metric1[objects.FieldKeyFirstSeen].(string)
	firstSeen2, _ := metric2[objects.FieldKeyFirstSeen].(string)
	if firstSeen1 == "" && firstSeen2 != "" {
		merged[objects.FieldKeyFirstSeen] = firstSeen2
	}

	lastSeen1, _ := metric1[MergeKeyLastSeen].(string)
	lastSeen2, _ := metric2[MergeKeyLastSeen].(string)
	if lastSeen2 > lastSeen1 {
		merged[MergeKeyLastSeen] = lastSeen2
	}
}

func populateErrorStatsAndTitle(merged map[string]any) {
	errorCount := 0
	if statusCountsAny, ok := merged[MergeKeyStatusCounts].(map[string]any); ok {
		for status, countAny := range statusCountsAny {
			if IsErrorStatus(status) {
				errorCount += IntFromAny(countAny)
			}
		}
	}
	merged[MergeKeyErrorEventCount] = errorCount

	eventCount := IntFromAny(merged[MergeKeyEventCount])
	if eventCount > 0 {
		merged[MergeKeyErrorRate] = float64(errorCount) / float64(eventCount)
	} else {
		merged[MergeKeyErrorRate] = float64(0)
	}

	windowStart, _ := merged[objects.FieldKeyAggregationWindowStart].(string)
	windowEnd, _ := merged[objects.FieldKeyAggregationWindowEnd].(string)
	merged[MergeKeyTitle] = fmt.Sprintf(TitleFmt, eventCount, windowStart, windowEnd)
}

// MergeMetrics combines two aggregation-metric maps (counts, IDs, error rate, title).
func MergeMetrics(prefix, separator string, metric1, metric2 map[string]any) map[string]any {
	merged := make(map[string]any)
	maps.Copy(merged, metric1)

	count1 := IntFromAny(metric1[MergeKeyEventCount])
	count2 := IntFromAny(metric2[MergeKeyEventCount])
	totalEvents := count1 + count2
	merged[MergeKeyEventCount] = totalEvents

	mergeEventAndStatusCounts(merged, metric1, metric2, totalEvents)
	mergeIntCountMapField(merged, metric1, metric2, MergeKeyObjectKindCounts)
	mergeIntCountMapField(merged, metric1, metric2, MergeKeyOperationCounts)
	mergeAggregatedIDsAndWindow(prefix, separator, merged, metric1, metric2)
	populateErrorStatsAndTitle(merged)

	return merged
}

// AsMetricMap type-asserts a batch-processor result to a metric map.
func AsMetricMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	return m, ok
}

// MergeAnyMetrics merges two batch results. False types return nil, false.
func MergeAnyMetrics(prefix, separator string, first, second any) (map[string]any, bool) {
	a, ok1 := AsMetricMap(first)
	b, ok2 := AsMetricMap(second)
	if !ok1 || !ok2 {
		return nil, false
	}
	return MergeMetrics(prefix, separator, a, b), true
}

// MergeIntMaps adds counts from m2 into a copy of m1.
func MergeIntMaps(m1, m2 map[string]int) map[string]int {
	merged := make(map[string]int, len(m1))
	maps.Copy(merged, m1)
	for k, v := range m2 {
		merged[k] += v
	}
	return merged
}
