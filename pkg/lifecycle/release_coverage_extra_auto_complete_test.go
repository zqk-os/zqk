package lifecycle

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestReleaseCoverageExtraAutoCompleteUpdates(t *testing.T) {
	if updates, ok := autoCompleteUpdates("unknown_kind_for_coverage", "in_progress"); ok || updates != nil {
		t.Fatalf("unknown kind auto completion = %v, %v", updates, ok)
	}
	for _, kind := range []string{"backlog_item", "test_case", "requirement", "priority_plan", "goal"} {
		for _, status := range []string{"in_progress", "testing", "planned", "originated", "active", "complete"} {
			updates, ok := autoCompleteUpdates(kind, status)
			if ok {
				next, _ := updates[objects.FieldKeyStatus].(string)
				if next == "" || next == status {
					t.Errorf("%s from %s auto completion status = %q", kind, status, next)
				}
			}
		}
	}
	if updates, ok := autoCompleteUpdates("backlog_item", " complete "); ok && updates[objects.FieldKeyStatus] == "" {
		t.Fatal("auto completion returned an empty status")
	}
}
