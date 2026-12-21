package storage

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func newFilterTestStorage(t *testing.T) *FileObjectStorage {
	t.Helper()
	root := t.TempDir()
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, root)
	fs, err := NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	return fs
}

func TestListFilteringReleaseCoverage_MatchesOperatorExpressions(t *testing.T) {
	fs := newFilterTestStorage(t)
	obj := map[string]any{
		objects.FieldKeyID:     "BLI-FILTER-001",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyTitle:  "Release coverage filter",
		objects.FieldKeyStatus: "planned",
		"priority":             5,
		"tags":                 []any{"alpha", "beta"},
		"nullable":             nil,
		"created_at":           "2026-06-15T12:00:00Z",
		"updated_at":           "2026-06-20T12:00:00Z",
		"workstream_refs":      []any{"WS-001", "WS-002"},
	}
	parsed := &objects.ParsedObject{ID: "BLI-FILTER-001", Kind: objects.KindBacklogItem, Raw: obj}

	cases := []struct {
		name    string
		filters map[string]any
		want    bool
	}{
		{"empty filter", map[string]any{}, true},
		{"equality match", map[string]any{"status": "planned"}, true},
		{"equality mismatch", map[string]any{"status": "complete"}, false},
		{"missing field equality", map[string]any{"absent": "x"}, false},
		{"eq operator", map[string]any{"status": map[string]any{"$eq": "planned"}}, true},
		{"ne operator", map[string]any{"status": map[string]any{"$ne": "complete"}}, true},
		{"ne missing field", map[string]any{"absent": map[string]any{"$ne": "complete"}}, true},
		{"gt", map[string]any{"priority": map[string]any{"$gt": 3}}, true},
		{"gt false", map[string]any{"priority": map[string]any{"$gt": 9}}, false},
		{"gte equal", map[string]any{"priority": map[string]any{"$gte": 5}}, true},
		{"lt", map[string]any{"priority": map[string]any{"$lt": 6}}, true},
		{"lte equal", map[string]any{"priority": map[string]any{"$lte": 5}}, true},
		{"comparison missing", map[string]any{"absent": map[string]any{"$gte": 1}}, false},
		{"contains", map[string]any{"title": map[string]any{"$contains": "coverage"}}, true},
		{"startsWith", map[string]any{"title": map[string]any{"$startsWith": "Release"}}, true},
		{"endsWith", map[string]any{"title": map[string]any{"$endsWith": "filter"}}, true},
		{"string operator missing", map[string]any{"absent": map[string]any{"$contains": "x"}}, false},
		{"in", map[string]any{"status": map[string]any{"$in": []any{"planned", "complete"}}}, true},
		{"in false", map[string]any{"status": map[string]any{"$in": []any{"complete"}}}, false},
		{"nin", map[string]any{"status": map[string]any{"$nin": []any{"complete"}}}, true},
		{"nin missing", map[string]any{"absent": map[string]any{"$nin": []any{"complete"}}}, true},
		{"has", map[string]any{"tags": map[string]any{"$has": "alpha"}}, true},
		{"hasAll", map[string]any{"tags": map[string]any{"$hasAll": []any{"alpha", "beta"}}}, true},
		{"hasAny", map[string]any{"tags": map[string]any{"$hasAny": []any{"gamma", "beta"}}}, true},
		{"array operator missing", map[string]any{"absent": map[string]any{"$hasAll": []any{"alpha"}}}, false},
		{"exists true", map[string]any{"title": map[string]any{"$exists": true}}, true},
		{"exists false", map[string]any{"absent": map[string]any{"$exists": false}}, true},
		{"exists invalid", map[string]any{"title": map[string]any{"$exists": "yes"}}, false},
		{"isNull true on nil", map[string]any{"nullable": map[string]any{"$isNull": true}}, true},
		{"isNull true on missing", map[string]any{"absent": map[string]any{"$isNull": true}}, true},
		{"isNull false", map[string]any{"title": map[string]any{"$isNull": false}}, true},
		{"isNull invalid", map[string]any{"title": map[string]any{"$isNull": "no"}}, false},
		{"unknown operator equality", map[string]any{"status": map[string]any{"$unknown": "planned"}}, true},
		{"created_at gte", map[string]any{"created_at": map[string]any{"$gte": "2026-06-01T00:00:00Z"}}, true},
		{"created_at gt", map[string]any{"created_at": map[string]any{"$gt": "2026-07-01T00:00:00Z"}}, false},
		{"updated_at lt", map[string]any{"updated_at": map[string]any{"$lt": "2026-07-01T00:00:00Z"}}, true},
		{"updated_at lte", map[string]any{"updated_at": map[string]any{"$lte": "2026-06-20T12:00:00Z"}}, true},
		{"before", map[string]any{"created_at": map[string]any{"$before": "2026-07-01T00:00:00Z"}}, true},
		{"after", map[string]any{"created_at": map[string]any{"$after": "2026-06-01T00:00:00Z"}}, true},
		{"on", map[string]any{"created_at": map[string]any{"$on": "2026-06-15T12:00:00Z"}}, true},
		{"onOrBefore", map[string]any{"created_at": map[string]any{"$onOrBefore": "2026-06-15T12:00:00Z"}}, true},
		{"onOrAfter", map[string]any{"created_at": map[string]any{"$onOrAfter": "2026-06-15T12:00:00Z"}}, true},
		{"date operator missing", map[string]any{"absent": map[string]any{"$before": "2026-06-15T12:00:00Z"}}, false},
		{"date operator unparsable", map[string]any{"title": map[string]any{"$before": "not a date"}}, false},
		{"between any slice", map[string]any{"created_at": map[string]any{"$between": []any{"2026-06-01T00:00:00Z", "2026-06-30T00:00:00Z"}}}, true},
		{"between string slice", map[string]any{"created_at": map[string]any{"$between": []string{"2026-07-01T00:00:00Z", "2026-07-30T00:00:00Z"}}}, false},
		{"between invalid type", map[string]any{"created_at": map[string]any{"$between": "2026"}}, false},
		{"between wrong length", map[string]any{"created_at": map[string]any{"$between": []any{"2026-06-01T00:00:00Z"}}}, false},
		{"between unparsable", map[string]any{"created_at": map[string]any{"$between": []any{"bad", "worse"}}}, false},
		{"between missing", map[string]any{"absent": map[string]any{"$between": []any{"2026-06-01T00:00:00Z", "2026-06-30T00:00:00Z"}}}, false},
		{"within unsupported", map[string]any{"created_at": map[string]any{"$within": "1d"}}, false},
		{"or map match", map[string]any{"$or": []map[string]any{{"status": "complete"}, {"status": "planned"}}}, true},
		{"or any match", map[string]any{"$or": []any{map[string]any{"status": "planned"}, "ignored"}}, true},
		{"or no match", map[string]any{"$or": []any{map[string]any{"status": "complete"}}}, false},
		{"and map match", map[string]any{"$and": []map[string]any{{"status": "planned"}, {"priority": 5}}}, true},
		{"and any mismatch", map[string]any{"$and": []any{map[string]any{"status": "planned"}, map[string]any{"priority": 1}}}, false},
		{"kernel ref membership", map[string]any{"workstream_ref": "WS-002"}, true},
		{"kernel ref missing membership", map[string]any{"workstream_ref": "WS-999"}, false},
		{"kernel ref list", map[string]any{"workstream_refs": []string{"WS-001", "WS-002"}}, true},
		{"kernel ref any list mismatch", map[string]any{"workstream_refs": []any{"WS-001"}}, false},
		{"kernel ref operator eq", map[string]any{"workstream_ref": map[string]any{"$eq": "WS-001"}}, true},
		{"kernel ref operator eq list", map[string]any{"workstream_ref": map[string]any{"$eq": []string{"WS-001", "WS-002"}}}, true},
		{"kernel ref operator eq any list", map[string]any{"workstream_ref": map[string]any{"$eq": []any{"WS-003"}}}, false},
		{"kernel ref operator has", map[string]any{"workstream_ref": map[string]any{"$has": "WS-002"}}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fs.matchesFiltersParsed(parsed, tc.filters); got != tc.want {
				t.Errorf("matchesFiltersParsed(%s) = %v, want %v", tc.name, got, tc.want)
			}
			if got := fs.matchesFilters(obj, tc.filters); got != tc.want {
				t.Errorf("matchesFilters(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}

	audit := &objects.ParsedObject{ID: "AUD-1", Kind: objects.KindAuditEvent, Raw: map[string]any{objects.FieldKeyKind: objects.KindAuditEvent}}
	if !fs.matchesFiltersParsed(audit, map[string]any{objects.FieldKeyNamespaceID: "other"}) {
		t.Error("audit events should ignore namespace filters")
	}
}

func TestListFilteringReleaseCoverage_SemanticTypeLookup(t *testing.T) {
	fs := newFilterTestStorage(t)
	if got := (&FileObjectStorage{}).getFieldSemanticType(objects.KindBacklogItem, "created_at"); got != "" {
		t.Errorf("semantic type without spec loader = %q", got)
	}
	if got := fs.getFieldSemanticType("kind_that_does_not_exist", "created_at"); got != "" {
		t.Errorf("semantic type for unknown kind = %q", got)
	}
	_ = fs.getFieldSemanticType(objects.KindBacklogItem, "created_at")
	_ = fs.getFieldSemanticType(objects.KindBacklogItem, "field_that_does_not_exist")

	actual := "2026-06-15T12:00:00Z"
	if !fs.matchesFilterOperator(actual, true, OpBefore, "2026-07-01T00:00:00Z", objects.KindBacklogItem, "created_at") {
		t.Error("created_at before July should match")
	}
	if fs.matchesFilterOperator(actual, true, OpAfter, "2026-07-01T00:00:00Z", objects.KindBacklogItem, "created_at") {
		t.Error("created_at after July should not match")
	}
	_ = context.Background()
}
