package objectget

import (
	"fmt"
	"strings"
)

// ValidateLookupID rejects filesystem paths, traversal sequences, control characters,
// and non-ASCII/shell metacharacters so object lookup commands (zqk object get /
// zqk_object_get) never interpret an object ID argument as a filesystem path.
func ValidateLookupID(id string) error {
	if id == "" || strings.TrimSpace(id) != id {
		return fmt.Errorf("invalid object ID %q: must be non-empty without leading or trailing whitespace", id)
	}
	if strings.HasPrefix(id, ".") || strings.Contains(id, "..") {
		return fmt.Errorf("invalid object ID %q: path-like or traversal sequences are not allowed", id)
	}
	if strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("invalid object ID %q: path separators are not allowed", id)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isAllowedPunct := c == '-' || c == '_' || c == ':' || c == '.'
		if !isAlphaNum && !isAllowedPunct {
			return fmt.Errorf("invalid object ID %q: contains disallowed character %q", id, c)
		}
	}
	return nil
}
