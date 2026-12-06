// Package koi provides the KernelObjectInspector veneer for nil-safe, fluent traversal
// and spec-driven status assertions on raw map[string]any kernel objects.
//
// Implemented under PRI-STARTER-COMMUNITY-031 for:
//   - BLI-TECH-DEBT-KOI-INSPECTOR
//   - BLI-TECH-DEBT-LOGGING-SIGNAL
//   - BLI-TECH-DEBT-QUERY-FACTORY
//   - BLI-TECH-DEBT-SWARM-METABOLISM
package koi

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
)

// Status returns the status string from an object map, or empty string if absent or nil.
func Status(m map[string]any) string {
	return GetString(m, objects.FieldKeyStatus)
}

// IsStatus reports whether m has the specified status (case-insensitive comparison).
func IsStatus(m map[string]any, expected string) bool {
	st := Status(m)
	return strings.EqualFold(st, expected)
}

// InProgress reports whether the object status is "in_progress".
func InProgress(m map[string]any) bool {
	return IsStatus(m, objects.ObjectStatusInProgress)
}

// NotInProgress reports whether the object status is NOT "in_progress".
func NotInProgress(m map[string]any) bool {
	return !InProgress(m)
}

func checkStatus(m map[string]any, fn func(sc objects.IStatusChecker, kind, status string) bool) bool {
	kind := Kind(m)
	st := Status(m)
	if kind == "" || st == "" {
		return false
	}
	sc := objects.GetGlobalStatusChecker()
	if sc == nil {
		return false
	}
	return fn(sc, kind, st)
}

// IsTerminal reports whether the object has reached a terminal lifecycle state,
// using the standard project-provided StatusChecker.
func IsTerminal(m map[string]any) bool {
	return checkStatus(m, func(sc objects.IStatusChecker, k, s string) bool { return sc.IsTerminal(k, s) })
}

// IsWorkDone reports whether the status is a work-interval finish (not archive),
// using the standard project-provided StatusChecker.
func IsWorkDone(m map[string]any) bool {
	return checkStatus(m, func(sc objects.IStatusChecker, k, s string) bool { return sc.IsWorkDone(k, s) })
}

// IsPreliminary reports whether the status is preliminary/draft/origin,
// using the standard project-provided StatusChecker.
func IsPreliminary(m map[string]any) bool {
	return checkStatus(m, func(sc objects.IStatusChecker, k, s string) bool { return sc.IsPreliminary(k, s) })
}

// IsArchive reports whether the status represents an archived/inactive state,
// using the standard project-provided StatusChecker.
func IsArchive(m map[string]any) bool {
	return checkStatus(m, func(sc objects.IStatusChecker, k, s string) bool { return sc.IsArchive(k, s) })
}

// IsSatisfied reports whether a satisfiable kind's predicate holds at this status,
// using the standard project-provided StatusChecker.
func IsSatisfied(m map[string]any) bool {
	return checkStatus(m, func(sc objects.IStatusChecker, k, s string) bool { return sc.IsSatisfied(k, s) })
}

// ID returns the object id from m, or empty string if absent or nil.
func ID(m map[string]any) string {
	return GetString(m, objects.FieldKeyID)
}

// Kind returns the object kind from m, or empty string if absent or nil.
func Kind(m map[string]any) string {
	return GetString(m, objects.FieldKeyKind)
}

// IsKind reports whether m has the specified kind (case-insensitive comparison).
func IsKind(m map[string]any, expected string) bool {
	return strings.EqualFold(Kind(m), expected)
}

// Title returns the object title from m, or empty string if absent or nil.
func Title(m map[string]any) string {
	return GetString(m, objects.FieldKeyTitle)
}

// Namespace returns the namespace_id from m, or empty string if absent or nil.
func Namespace(m map[string]any) string {
	return GetString(m, objects.FieldKeyNamespaceID)
}

// GetString returns the string value for key, or empty string if missing or non-string.
func GetString(m map[string]any, key string) string {
	return GetStringOr(m, key, "")
}

func getValue(m map[string]any, key string) (any, bool) {
	if m == nil {
		return nil, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil, false
	}
	return v, true
}

func float64ToInt(val float64) (int, bool) {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	// float64(math.MaxInt) rounds up to 2^63 on 64-bit platforms, so use strict '<' on upper bound.
	if val < float64(math.MinInt) || val >= float64(math.MaxInt) {
		return 0, false
	}
	return int(val), true
}

func float64ToInt64(val float64) (int64, bool) {
	if math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	// float64(math.MaxInt64) rounds up to 2^63, so use strict '<' on upper bound.
	if val < float64(math.MinInt64) || val >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(val), true
}

func getInt(v any) (int, bool) {
	switch val := v.(type) {
	case int:
		return val, true
	case int32:
		return int(val), true
	case int16:
		return int(val), true
	case int8:
		return int(val), true
	case int64:
		if val < int64(math.MinInt) || val > int64(math.MaxInt) {
			return 0, false
		}
		return int(val), true
	case float64:
		return float64ToInt(val)
	case float32:
		return float64ToInt(float64(val))
	case json.Number:
		if i, err := strconv.Atoi(string(val)); err == nil {
			return i, true
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
			return i, true
		}
	}
	return 0, false
}

func getInt64(v any) (int64, bool) {
	switch val := v.(type) {
	case int64:
		return val, true
	case int:
		return int64(val), true
	case int32:
		return int64(val), true
	case float64:
		return float64ToInt64(val)
	case float32:
		return float64ToInt64(float64(val))
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i, true
		}
	case string:
		if i, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return i, true
		}
	}
	return 0, false
}

// GetStringOr returns the string value for key, or fallback if missing or non-string.
func GetStringOr(m map[string]any, key string, fallback string) string {
	v, ok := getValue(m, key)
	if !ok {
		return fallback
	}
	if s, ok := v.(string); ok {
		return s
	}
	if fmtStr, ok := v.(fmt.Stringer); ok {
		return fmtStr.String()
	}
	return fallback
}

// GetStringSlice extracts a slice of strings from key, converting []any or []string elements.
func GetStringSlice(m map[string]any, key string) []string {
	v, ok := getValue(m, key)
	if !ok {
		return nil
	}
	switch s := v.(type) {
	case []string:
		out := make([]string, len(s))
		copy(out, s)
		return out
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if item == nil {
				continue
			}
			if str, ok := item.(string); ok {
				out = append(out, str)
			} else {
				out = append(out, fmt.Sprint(item))
			}
		}
		return out
	case string:
		if s == "" {
			return nil
		}
		return []string{s}
	default:
		return nil
	}
}

// GetSlice returns a []any slice from m at key, or nil if absent or non-slice.
func GetSlice(m map[string]any, key string) []any {
	v, ok := getValue(m, key)
	if !ok {
		return nil
	}
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

// GetMap returns a map[string]any for key, or nil if missing or non-map.
func GetMap(m map[string]any, key string) map[string]any {
	v, ok := getValue(m, key)
	if !ok {
		return nil
	}
	if subMap, ok := v.(map[string]any); ok {
		return subMap
	}
	return nil
}

// GetIntOr returns an int value for key, coercing numeric types and strings, or fallback on failure.
func GetIntOr(m map[string]any, key string, fallback int) int {
	v, ok := getValue(m, key)
	if !ok {
		return fallback
	}
	if i, ok := getInt(v); ok {
		return i
	}
	return fallback
}

// GetInt64Or returns an int64 value for key, coercing numeric types and strings, or fallback on failure.
func GetInt64Or(m map[string]any, key string, fallback int64) int64 {
	v, ok := getValue(m, key)
	if !ok {
		return fallback
	}
	if i, ok := getInt64(v); ok {
		return i
	}
	return fallback
}

// GetBoolOr returns a bool value for key, coercing strings ("true", "1") or fallback on failure.
func GetBoolOr(m map[string]any, key string, fallback bool) bool {
	v, ok := getValue(m, key)
	if !ok {
		return fallback
	}
	switch val := v.(type) {
	case bool:
		return val
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(val)); err == nil {
			return b
		}
	case int:
		return val != 0
	case int64:
		return val != 0
	}
	return fallback
}

// GetTime parses a time.Time value from key (supporting time.Time or RFC3339 strings).
func GetTime(m map[string]any, key string) (time.Time, bool) {
	v, ok := getValue(m, key)
	if !ok {
		return time.Time{}, false
	}
	switch val := v.(type) {
	case time.Time:
		return val, true
	case string:
		trimmed := strings.TrimSpace(val)
		if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
			return t, true
		}
		if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// SetStatus sets the status field on m. Safe on nil map (no-op).
func SetStatus(m map[string]any, status string) {
	if m == nil {
		return
	}
	m[objects.FieldKeyStatus] = status
}

// Set sets a key-value pair on m. Safe on nil map (no-op).
func Set(m map[string]any, key string, val any) {
	if m == nil {
		return
	}
	m[key] = val
}

// Inspector wraps a map[string]any with nil-tolerant fluent inspector methods.
type Inspector struct {
	raw map[string]any
}

// Wrap wraps an object map with fluent inspection and assertion methods.
func Wrap(m map[string]any) Inspector {
	return Inspector{raw: m}
}

// Raw returns the underlying raw map.
func (i Inspector) Raw() map[string]any {
	return i.raw
}

// IsNil reports whether the underlying map is nil.
func (i Inspector) IsNil() bool {
	return i.raw == nil
}

// ID returns the object id.
func (i Inspector) ID() string {
	return ID(i.raw)
}

// Kind returns the object kind.
func (i Inspector) Kind() string {
	return Kind(i.raw)
}

// IsKind reports whether kind matches expected (case-insensitive).
func (i Inspector) IsKind(expected string) bool {
	return IsKind(i.raw, expected)
}

// Title returns the object title.
func (i Inspector) Title() string {
	return Title(i.raw)
}

// Status returns the object status.
func (i Inspector) Status() string {
	return Status(i.raw)
}

// Namespace returns the namespace_id.
func (i Inspector) Namespace() string {
	return Namespace(i.raw)
}

// IsStatus reports whether status matches expected (case-insensitive).
func (i Inspector) IsStatus(expected string) bool {
	return IsStatus(i.raw, expected)
}

// InProgress reports whether status is "in_progress".
func (i Inspector) InProgress() bool {
	return InProgress(i.raw)
}

// NotInProgress reports whether status is not "in_progress".
func (i Inspector) NotInProgress() bool {
	return NotInProgress(i.raw)
}

// IsTerminal reports whether status is in a terminal state.
func (i Inspector) IsTerminal() bool {
	return IsTerminal(i.raw)
}

// IsWorkDone reports whether status is a work-interval finish.
func (i Inspector) IsWorkDone() bool {
	return IsWorkDone(i.raw)
}

// IsPreliminary reports whether status is preliminary/draft/origin.
func (i Inspector) IsPreliminary() bool {
	return IsPreliminary(i.raw)
}

// IsArchive reports whether status is archived/inactive.
func (i Inspector) IsArchive() bool {
	return IsArchive(i.raw)
}

// IsSatisfied reports whether status is satisfied.
func (i Inspector) IsSatisfied() bool {
	return IsSatisfied(i.raw)
}

// GetString returns string value or empty string.
func (i Inspector) GetString(key string) string {
	return GetString(i.raw, key)
}

// GetStringOr returns string value or fallback.
func (i Inspector) GetStringOr(key string, fallback string) string {
	return GetStringOr(i.raw, key, fallback)
}

// GetStringSlice extracts string slice.
func (i Inspector) GetStringSlice(key string) []string {
	return GetStringSlice(i.raw, key)
}

// GetSlice returns a []any slice from m at key, or nil if absent or non-slice.
func (i Inspector) GetSlice(key string) []any {
	return GetSlice(i.raw, key)
}

// GetMap extracts nested map.
func (i Inspector) GetMap(key string) map[string]any {
	return GetMap(i.raw, key)
}

// GetIntOr extracts int with fallback.
func (i Inspector) GetIntOr(key string, fallback int) int {
	return GetIntOr(i.raw, key, fallback)
}

// GetInt64Or extracts int64 with fallback.
func (i Inspector) GetInt64Or(key string, fallback int64) int64 {
	return GetInt64Or(i.raw, key, fallback)
}

// GetBoolOr extracts bool with fallback.
func (i Inspector) GetBoolOr(key string, fallback bool) bool {
	return GetBoolOr(i.raw, key, fallback)
}

// GetTime extracts parsed time.Time.
func (i Inspector) GetTime(key string) (time.Time, bool) {
	return GetTime(i.raw, key)
}

// SetStatus sets status and returns the inspector for method chaining.
func (i Inspector) SetStatus(status string) Inspector {
	SetStatus(i.raw, status)
	return i
}

// Set sets key-value pair and returns the inspector for method chaining.
func (i Inspector) Set(key string, val any) Inspector {
	Set(i.raw, key, val)
	return i
}
