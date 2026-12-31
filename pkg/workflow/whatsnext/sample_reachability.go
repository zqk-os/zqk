package whatsnext

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

const (
	// SignalNotReachableByDeadline is the canonical signal text when a measure cannot reach its sample target by its deadline.
	SignalNotReachableByDeadline = "not reachable by the deadline"

	reachabilityStatusReachable     = "reachable"
	reachabilityStatusUnreachable   = "not_reachable_by_deadline"
	reachabilityStatusTargetReached = "target_reached"

	maxProjectionDays = 36500.0
	secondsPerDay     = 86400.0
)

// SampleReachabilitySignal reports whether a metric or criterion with a sample_target and deadline
// can reach its target at the observed sample rate.
type SampleReachabilitySignal struct {
	ObjectID             string  `json:"object_id" yaml:"object_id"`
	Kind                 string  `json:"kind" yaml:"kind"`
	Title                string  `json:"title,omitempty" yaml:"title,omitempty"`
	SampleTarget         int     `json:"sample_target" yaml:"sample_target"`
	ObservedSamples      int     `json:"observed_samples" yaml:"observed_samples"`
	ObservedRatePerDay   float64 `json:"observed_rate_per_day" yaml:"observed_rate_per_day"`
	Deadline             string  `json:"deadline" yaml:"deadline"`
	Reachable            bool    `json:"reachable" yaml:"reachable"`
	ExpectedDecisionDate string  `json:"expected_decision_date,omitempty" yaml:"expected_decision_date,omitempty"`
	Status               string  `json:"status" yaml:"status"`
	Signal               string  `json:"signal" yaml:"signal"`
}

// EvaluateSampleReachabilityFromStorage scans active base_metric and criteria objects in storage
// and returns reachability signals for any declaring both sample_target and deadline.
func EvaluateSampleReachabilityFromStorage(ctx context.Context, sp StrategicObjectLister, now time.Time) []SampleReachabilitySignal {
	if sp == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	secCtx := resolveWhatsNextSecurityContext(ctx)
	storageCtx := pkgctx.GetStorageContext()

	var signals []SampleReachabilitySignal
	for _, kind := range []string{objects.KindBaseMetric, objects.KindCriteria} {
		res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			NotArchived(kind).
			Build())
		if err != nil || res == nil {
			continue
		}
		for _, obj := range res.Objects {
			if sig, ok := EvaluateSampleReachabilityAt(obj, now); ok {
				signals = append(signals, *sig)
			}
		}
	}

	sort.Slice(signals, func(i, j int) bool {
		return signals[i].ObjectID < signals[j].ObjectID
	})
	return signals
}

// EvaluateSampleReachabilityAt evaluates sample-target reachability for a single metric or criterion object.
func EvaluateSampleReachabilityAt(obj map[string]any, now time.Time) (*SampleReachabilitySignal, bool) {
	if obj == nil {
		return nil, false
	}
	if isTerminalReachabilityObject(obj) {
		return nil, false
	}
	target, ok := extractIntField(obj, objects.FieldKeySampleTarget)
	if !ok || target <= 0 {
		return nil, false
	}
	deadlineRaw := strings.TrimSpace(objects.GetString(obj, objects.FieldKeyDeadline))
	if deadlineRaw == "" {
		return nil, false
	}
	deadline, ok := parseReachabilityTime(deadlineRaw, true)
	if !ok {
		return nil, false
	}

	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	observed := extractObservedSamples(obj)
	start, hasStart := extractFirstTimestamp(obj, objects.FieldKeyFirstSeen, objects.FieldKeyWindowStart, objects.FieldKeyCreatedAt)
	refNow := now
	if lastSeen, hasLast := extractFirstTimestamp(obj, objects.FieldKeyLastSeen, objects.FieldKeyWindowEnd); hasLast {
		if !hasStart || lastSeen.After(start) {
			refNow = lastSeen
		}
	}

	var ratePerDay float64
	if hasStart && refNow.After(start) {
		elapsedDays := refNow.Sub(start).Seconds() / secondsPerDay
		if elapsedDays > 0 {
			ratePerDay = math.Round((float64(observed)/elapsedDays)*100) / 100
		}
	}

	sig := &SampleReachabilitySignal{
		ObjectID:           strings.TrimSpace(objects.GetString(obj, objects.FieldKeyID)),
		Kind:               strings.TrimSpace(objects.GetString(obj, objects.FieldKeyKind)),
		Title:              strings.TrimSpace(objects.GetString(obj, objects.FieldKeyTitle)),
		SampleTarget:       target,
		ObservedSamples:    observed,
		ObservedRatePerDay: ratePerDay,
		Deadline:           deadline.UTC().Format("2006-01-02"),
	}

	if observed >= target {
		sig.Reachable = true
		sig.Status = reachabilityStatusTargetReached
		sig.ExpectedDecisionDate = refNow.UTC().Format("2006-01-02")
		sig.Signal = fmt.Sprintf("target reached (%d/%d samples)", observed, target)
		return sig, true
	}

	if !refNow.Before(deadline) || ratePerDay <= 0 {
		sig.Reachable = false
		sig.Status = reachabilityStatusUnreachable
		sig.Signal = SignalNotReachableByDeadline
		return sig, true
	}

	remaining := float64(target - observed)
	daysNeeded := remaining / ratePerDay
	if daysNeeded > maxProjectionDays {
		sig.Reachable = false
		sig.Status = reachabilityStatusUnreachable
		sig.Signal = SignalNotReachableByDeadline
		return sig, true
	}

	expected := refNow.Add(time.Duration(daysNeeded * float64(24*time.Hour)))
	if expected.After(deadline) {
		sig.Reachable = false
		sig.Status = reachabilityStatusUnreachable
		sig.Signal = SignalNotReachableByDeadline
		return sig, true
	}

	sig.Reachable = true
	sig.Status = reachabilityStatusReachable
	sig.ExpectedDecisionDate = expected.UTC().Format("2006-01-02")
	sig.Signal = fmt.Sprintf("expected decision date: %s", sig.ExpectedDecisionDate)
	return sig, true
}

func isTerminalReachabilityObject(obj map[string]any) bool {
	st := strings.ToLower(strings.TrimSpace(objects.GetString(obj, objects.FieldKeyStatus)))
	switch st {
	case objects.ObjectStatusComplete, objects.ObjectStatusCompleted, objects.ObjectStatusValidated,
		objects.ObjectStatusArchived, objects.ObjectStatusRejected, objects.ObjectStatusCancelled:
		return true
	default:
		return false
	}
}

func extractObservedSamples(obj map[string]any) int {
	if n, ok := extractIntField(obj, objects.FieldKeySampleCount); ok && n >= 0 {
		return n
	}
	if n, ok := extractIntField(obj, objects.FieldKeyCollectionCount); ok && n > 0 {
		return n
	}
	if n, ok := extractIntField(obj, objects.FieldKeyObjectCount); ok && n > 0 {
		return n
	}
	return 0
}

func extractIntField(obj map[string]any, key string) (int, bool) {
	raw, ok := obj[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	default:
		return 0, false
	}
}

func extractFirstTimestamp(obj map[string]any, keys ...string) (time.Time, bool) {
	for _, k := range keys {
		raw := strings.TrimSpace(objects.GetString(obj, k))
		if raw == "" {
			continue
		}
		if t, ok := parseReachabilityTime(raw, false); ok {
			return t, true
		}
	}
	return time.Time{}, false
}

func parseReachabilityTime(raw string, endOfDayForDateOnly bool) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		if endOfDayForDateOnly {
			t = t.Add(23*time.Hour + 59*time.Minute + 59*time.Second)
		}
		return t.UTC(), true
	}
	return time.Time{}, false
}
