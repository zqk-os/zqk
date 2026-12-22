package query

import (
	"strings"
	"testing"
)

func TestValidateQueryKindsChecksKnownAndUnknownKinds(t *testing.T) {
	if err := validateQueryKinds([]string{"backlog_item", "requirement"}); err != nil {
		t.Fatalf("known kinds rejected: %v", err)
	}
	err := validateQueryKinds([]string{"no_such_kind"})
	if err == nil || !strings.Contains(err.Error(), "unknown object kind: no_such_kind") {
		t.Fatalf("unknown kind error = %v; want unknown object kind: no_such_kind", err)
	}
	if err := validateQueryKinds(nil); err != nil {
		t.Fatalf("unlabeled query rejected: %v", err)
	}
}
