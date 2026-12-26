package system

import (
	"github.com/zqk-os/zqk/pkg/systemcheck/asynccheck"
)

// isHexString checks if a string contains only hexadecimal characters (delegates to asynccheck).
func isHexString(s string) bool {
	return asynccheck.IsHexString(s)
}
