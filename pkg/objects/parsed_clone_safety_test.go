package objects

import "testing"

func TestParsedObject_DeepCloneIsolatesNestedRaw(t *testing.T) {
	var nilObj *ParsedObject
	if nilObj.Clone() != nil {
		t.Fatal("nil ParsedObject.Clone() should return nil")
	}

	orig := &ParsedObject{
		ID:   "BLI-1",
		Kind: "backlog_item",
		Raw: map[string]any{
			"nested": map[string]any{
				"key": "orig",
				"arr": []any{map[string]any{"inner": "v1"}},
			},
			"tags":     []string{"a", "b"},
			"any_map":  map[any]any{"k": []any{"x"}},
			"map_list": []map[string]any{{"m": "orig"}},
		},
		GoalRefs: []string{"GOL-1"},
	}

	cloned := orig.Clone()

	// Mutate nested containers on clone
	cloned.Raw["nested"].(map[string]any)["key"] = "mutated"
	cloned.Raw["nested"].(map[string]any)["arr"].([]any)[0].(map[string]any)["inner"] = "mutated"
	cloned.Raw["tags"].([]string)[0] = "mutated"
	cloned.Raw["any_map"].(map[any]any)["k"].([]any)[0] = "mutated"
	cloned.Raw["map_list"].([]map[string]any)[0]["m"] = "mutated"
	cloned.GoalRefs[0] = "mutated"

	if orig.Raw["nested"].(map[string]any)["key"] != "orig" {
		t.Fatal("nested map in orig.Raw was mutated via clone")
	}
	if orig.Raw["nested"].(map[string]any)["arr"].([]any)[0].(map[string]any)["inner"] != "v1" {
		t.Fatal("nested slice-of-map in orig.Raw was mutated via clone")
	}
	if orig.Raw["tags"].([]string)[0] != "a" {
		t.Fatal("string slice in orig.Raw was mutated via clone")
	}
	if orig.Raw["any_map"].(map[any]any)["k"].([]any)[0] != "x" {
		t.Fatal("map[any]any in orig.Raw was mutated via clone")
	}
	if orig.Raw["map_list"].([]map[string]any)[0]["m"] != "orig" {
		t.Fatal("[]map[string]any in orig.Raw was mutated via clone")
	}
	if orig.GoalRefs[0] != "GOL-1" {
		t.Fatal("GoalRefs in orig was mutated via clone")
	}
}

func TestDeepCloneMap_NilAndTypedContainers(t *testing.T) {
	if DeepCloneMap(nil) != nil {
		t.Fatal("DeepCloneMap(nil) should return nil")
	}

	orig := map[string]any{
		"labels": map[string]string{"env": "prod"},
		"bytes":  []byte("hello"),
	}
	cloned := DeepCloneMap(orig)
	cloned["labels"].(map[string]string)["env"] = "mutated"
	cloned["bytes"].([]byte)[0] = 'X'

	if orig["labels"].(map[string]string)["env"] != "prod" {
		t.Fatal("map[string]string in orig was mutated via DeepCloneMap")
	}
	if string(orig["bytes"].([]byte)) != "hello" {
		t.Fatal("[]byte in orig was mutated via DeepCloneMap")
	}
}
