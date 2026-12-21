package storage

import (
	"math"
	"reflect"
	"testing"
)

type namedFloat float64
type namedFloat32 float32

func TestSanitizeNonFiniteFloats_ReplacesNonFiniteValuesAcrossContainers(t *testing.T) {
	input := map[string]any{
		"nan":    math.NaN(),
		"posinf": math.Inf(1),
		"neginf": math.Inf(-1),
		"finite": 1.5,
		"f32nan": float32(math.NaN()),
		"f32ok":  float32(2.5),
		"nested": map[string]any{"inf": math.Inf(1), "text": "keep"},
		"object": CompressedObject{"nan": math.NaN(), "id": "BLI-1"},
		"objects": []CompressedObject{
			{"value": math.Inf(-1)},
		},
		"maps": []map[string]any{
			{"value": math.NaN()},
		},
		"list":       []any{math.Inf(1), "ok", []any{math.NaN()}},
		"named":      namedFloat(math.NaN()),
		"namedok":    namedFloat(3),
		"named32":    namedFloat32(math.Inf(1)),
		"named32ok":  namedFloat32(4),
		"typedSlice": []float64{math.NaN(), 7},
		"typedMap":   map[string]float64{"inf": math.Inf(1)},
		"integer":    9,
		"snapshot":   &SnapshotData{Objects: []CompressedObject{{"score": math.NaN()}}},
	}

	got, ok := sanitizeNonFiniteFloats(input).(map[string]any)
	if !ok {
		t.Fatalf("sanitized map has type %T", sanitizeNonFiniteFloats(input))
	}

	wantZero := []string{"nan", "posinf", "neginf", "f32nan", "named", "named32"}
	for _, key := range wantZero {
		switch v := got[key].(type) {
		case float64:
			if v != 0 {
				t.Errorf("%s = %v, want 0", key, v)
			}
		case float32:
			if v != 0 {
				t.Errorf("%s = %v, want 0", key, v)
			}
		default:
			t.Errorf("%s has unexpected type %T", key, got[key])
		}
	}
	if got["finite"] != 1.5 || got["f32ok"] != float32(2.5) || got["integer"] != 9 {
		t.Errorf("finite values changed: finite=%v f32=%v integer=%v", got["finite"], got["f32ok"], got["integer"])
	}
	if got["namedok"] != 3.0 || got["named32ok"] != float32(4) {
		t.Errorf("finite named floats changed: %v %v", got["namedok"], got["named32ok"])
	}

	nested := got["nested"].(map[string]any)
	if nested["inf"] != 0.0 || nested["text"] != "keep" {
		t.Errorf("nested map = %#v", nested)
	}
	object := got["object"].(CompressedObject)
	if object["nan"] != 0.0 || object["id"] != "BLI-1" {
		t.Errorf("compressed object = %#v", object)
	}
	objects := got["objects"].([]CompressedObject)
	if objects[0]["value"] != 0.0 {
		t.Errorf("compressed object slice = %#v", objects)
	}
	maps := got["maps"].([]map[string]any)
	if maps[0]["value"] != 0.0 {
		t.Errorf("map slice = %#v", maps)
	}
	list := got["list"].([]any)
	if list[0] != 0.0 || list[1] != "ok" || list[2].([]any)[0] != 0.0 {
		t.Errorf("list = %#v", list)
	}
	if !reflect.DeepEqual(got["typedSlice"], []any{0.0, 7.0}) {
		t.Errorf("typed slice = %#v", got["typedSlice"])
	}
	typedMap := got["typedMap"].(map[string]any)
	if typedMap["inf"] != 0.0 {
		t.Errorf("typed map = %#v", typedMap)
	}
	snapshot := got["snapshot"].(*SnapshotData)
	if snapshot.Objects[0]["score"] != 0.0 {
		t.Errorf("snapshot = %#v", snapshot)
	}

	if sanitizeNonFiniteFloats((*SnapshotData)(nil)) != nil {
		t.Error("nil snapshot pointer should remain nil")
	}
	empty := sanitizeNonFiniteFloats(&SnapshotData{}).(*SnapshotData)
	if empty.Objects != nil {
		t.Errorf("snapshot without objects gained objects: %#v", empty.Objects)
	}
	if input["nan"].(float64) == 0 {
		t.Error("sanitizing must not mutate the original map")
	} else if !math.IsNaN(input["nan"].(float64)) {
		t.Error("original NaN changed")
	}
}

func TestCalculateChecksum_AcceptsNonFiniteSnapshotValues(t *testing.T) {
	withNaN := &CompressedSnapshot{Data: &SnapshotData{Objects: []CompressedObject{{
		"id":    "BLI-1",
		"score": math.NaN(),
	}}}}
	withZero := &CompressedSnapshot{Data: &SnapshotData{Objects: []CompressedObject{{
		"id":    "BLI-1",
		"score": 0.0,
	}}}}

	got, err := CalculateChecksum(withNaN)
	if err != nil {
		t.Fatalf("checksum with NaN failed: %v", err)
	}
	want, err := CalculateChecksum(withZero)
	if err != nil {
		t.Fatalf("checksum with zero failed: %v", err)
	}
	if got != want {
		t.Fatalf("non-finite value checksum %s differs from sanitized value checksum %s", got, want)
	}
	if _, err := CalculateChecksum(nil); err == nil {
		t.Fatal("nil snapshot should return an error")
	}
}
