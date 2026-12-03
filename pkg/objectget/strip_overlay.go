package objectget

import (
	"strings"

	"github.com/zqk-os/zqk/pkg/storage"
)

// Overlay metadata keys injected by applyReferenceResolverOverlay / object get.
const (
	overlayKeyApplied   = "reference_resolver_overlay_applied"
	overlayKeyPrefix    = "reference_resolver_overlay_"
	resolvedFieldPrefix = "resolved_"
)

// IsReferenceResolverOverlayFieldKey reports whether k is get-time hydration metadata
// (reference_resolver_overlay_*, resolved_*_ref(s), or child rollup overlays injected
// by `object get`), not durable spec fields like resolved_at.
//
// Stripping these keys keeps CAS sealed while allowing `object get -f yaml` output
// to round-trip cleanly through `object update --file` (#1335).
func IsReferenceResolverOverlayFieldKey(k string) bool {
	if k == overlayKeyApplied || strings.HasPrefix(k, overlayKeyPrefix) {
		return true
	}
	switch k {
	case "child_rollup",
		"milestone_complete",
		"milestone_percent_complete",
		"milestone_complete_via_criteria_refs",
		"milestone_percent_complete_via_criteria_refs",
		"priority_plan_complete",
		"priority_plan_percent_complete":
		return true
	}
	if !strings.HasPrefix(k, resolvedFieldPrefix) {
		return false
	}
	rest := strings.TrimPrefix(k, resolvedFieldPrefix)
	return strings.HasSuffix(rest, "_ref") || strings.HasSuffix(rest, "_refs")
}

// StripReferenceResolverOverlayFields removes get-time hydration keys from obj in place.
// FieldUnset sentinels are kept so --unset-field can scrub polluted CAS instances.
// Returns the number of keys removed. Safe on nil.
func StripReferenceResolverOverlayFields(obj map[string]any) int {
	if obj == nil {
		return 0
	}
	n := 0
	for k, v := range obj {
		if !IsReferenceResolverOverlayFieldKey(k) {
			continue
		}
		if storage.IsFieldUnset(v) {
			continue
		}
		delete(obj, k)
		n++
	}
	return n
}
