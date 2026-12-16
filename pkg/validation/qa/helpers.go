package qa

import (
	"github.com/zqk-os/zqk/pkg/objects"
)

// IsObjectComplete reports whether an object map has a complete status.
func IsObjectComplete(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	status, _ := obj[objects.FieldKeyStatus].(string)
	return IsCompleteStatus(status)
}

// hasStringEvidence is a backward compatibility alias for package-internal callers and tests.
func hasStringEvidence(value any) bool {
	return HasStringEvidence(value)
}

// IsTestCaseProven reports whether a test case object map satisfies completion proof.
func IsTestCaseProven(tc map[string]any) bool {
	if tc == nil {
		return false
	}
	tStatus, _ := tc[objects.FieldKeyStatus].(string)
	remVal, hasRem := tc[objects.FieldKeyRemainingOpenCount]
	if !hasRem {
		return IsCompleteStatus(tStatus)
	}
	remOpen, ok := coerceNonNegInt(remVal)
	return IsCompleteStatus(tStatus) && ok && remOpen == 0
}

func coerceNonNegInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n >= 0
	case int32:
		return int(n), n >= 0
	case int64:
		return int(n), n >= 0
	case float64:
		return int(n), n >= 0 && n == float64(int(n))
	case float32:
		return int(n), n >= 0 && n == float32(int(n))
	default:
		return 0, false
	}
}
