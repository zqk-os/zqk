package internal

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func TestReleaseCoverageExtraGroupResults(t *testing.T) {
	if got := groupResults(nil, "status"); got != nil {
		t.Fatalf("nil result = %+v", got)
	}
	empty := &storage.QueryResult{}
	if got := groupResults(empty, "status"); got != empty {
		t.Fatal("empty result was replaced")
	}

	result := &storage.QueryResult{
		Objects: []map[string]any{
			nil,
			{"id": "BLI-1", "kind": "backlog_item", "status": "open", "priority": "high"},
			{"_id": "BLI-2", "kind": "backlog_item", "status": "open", "priority": 2},
			{"id": "BLI-3", "kind": "backlog_item", "status": "done"},
			{"id": "BLI-4", "kind": "backlog_item", "status": ""},
		},
		Meta: map[string]any{"source": "test"},
	}
	grouped := groupResults(result, "status, priority")
	if grouped.Meta["source"] != "test" {
		t.Errorf("metadata was lost: %v", grouped.Meta)
	}
	if grouped.Meta["total_groups"] != len(grouped.Groups) {
		t.Errorf("total_groups = %v, groups = %d", grouped.Meta["total_groups"], len(grouped.Groups))
	}
	if len(grouped.Groups["open, high"]) != 1 || len(grouped.Groups["open, 2"]) != 1 {
		t.Errorf("composite groups = %v", grouped.Groups)
	}
	if len(grouped.Groups["done, (none)"]) != 1 || len(grouped.Groups["(none), (none)"]) != 1 {
		t.Errorf("missing-value groups = %v", grouped.Groups)
	}
	if result.Objects[2]["id"] != "BLI-2" {
		t.Errorf("_id was not copied to id: %v", result.Objects[2])
	}

	visibility := &storage.QueryResult{Objects: []map[string]any{
		{"kind": internalKindLifecycle, objects.FieldKeyFilePath: "defs/goal_lifecycle.yaml", "visibility": "public"},
		{"kind": internalKindLifecycle, objects.FieldKeyObjectType: "requirement"},
		{"kind": internalKindObjectSpec, objects.FieldKeyOntology: "goal", "visibility": "public"},
		{"kind": internalKindObjectSpec, objects.FieldKeyFilePath: "specs/backlog_item.yaml"},
		{"id": "GOAL-1", "kind": "goal"},
		{"id": "X-1", "kind": "unknown_kind_for_coverage"},
		{"id": "X-2"},
		{"id": "BLI-9", "kind": "backlog_item", "visibility": "public"},
	}}
	byVisibility := groupResults(visibility, objects.FieldKeyVisibility)
	if byVisibility.Groups == nil {
		t.Fatal("visibility grouping produced no groups")
	}
	internal := byVisibility.Groups[internalSourceInternal]
	if len(internal) < 4 {
		t.Errorf("internal visibility group = %d objects: %v", len(internal), byVisibility.Groups)
	}
	publicIDs := map[string]bool{}
	for _, obj := range byVisibility.Groups["public"] {
		if id, ok := obj["id"].(string); ok {
			publicIDs[id] = true
		}
	}
	if !publicIDs["GOAL-1"] || !publicIDs["BLI-9"] || len(publicIDs) != 2 {
		t.Errorf("public visibility group = %v", byVisibility.Groups["public"])
	}
	ids := map[string]bool{}
	for _, obj := range visibility.Objects {
		if id, ok := obj["id"].(string); ok {
			ids[id] = true
		}
	}
	for _, want := range []string{"goal_lifecycle", "requirement_lifecycle", "goal", "backlog_item"} {
		if !ids[want] {
			t.Errorf("derived id %q missing from %v", want, ids)
		}
	}
}

func TestReleaseCoverageExtraEnsureObjectID(t *testing.T) {
	ensureObjectID(nil)
	existing := map[string]any{"id": "BLI-1", "_id": "other"}
	ensureObjectID(existing)
	if existing["id"] != "BLI-1" {
		t.Errorf("existing id changed to %v", existing["id"])
	}
	unknown := map[string]any{"kind": "goal"}
	ensureObjectID(unknown)
	if _, ok := unknown["id"]; ok {
		t.Errorf("missing id was invented: %v", unknown)
	}
}
