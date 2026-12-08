package koi

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

type testStringer string

func (s testStringer) String() string { return string(s) }

func TestKoiCoercionsNilGuardsAndInspectorWrappers(t *testing.T) {
	t.Parallel()

	// getInt: all numeric/string branches including overflow & invalid
	m := map[string]any{
		"i":        int(7),
		"i8":       int8(8),
		"i16":      int16(16),
		"i32":      int32(32),
		"i64":      int64(64),
		"f32":      float32(3.0),
		"f64":      float64(4.0),
		"f64_ovf":  math.Inf(1),
		"jnum":     json.Number("99"),
		"jnum_bad": json.Number("bad"),
		"str_num":  " 42 ",
		"str_bad":  "nope",
		"non_num":  struct{}{},
	}
	if got := GetIntOr(m, "i", -1); got != 7 {
		t.Fatalf("GetIntOr(i) = %d, want 7", got)
	}
	if got := GetIntOr(m, "i8", -1); got != 8 {
		t.Fatalf("GetIntOr(i8) = %d, want 8", got)
	}
	if got := GetIntOr(m, "i16", -1); got != 16 {
		t.Fatalf("GetIntOr(i16) = %d, want 16", got)
	}
	if got := GetIntOr(m, "i32", -1); got != 32 {
		t.Fatalf("GetIntOr(i32) = %d, want 32", got)
	}
	if got := GetIntOr(m, "i64", -1); got != 64 {
		t.Fatalf("GetIntOr(i64) = %d, want 64", got)
	}
	if got := GetIntOr(m, "f32", -1); got != 3 {
		t.Fatalf("GetIntOr(f32) = %d, want 3", got)
	}
	if got := GetIntOr(m, "f64", -1); got != 4 {
		t.Fatalf("GetIntOr(f64) = %d, want 4", got)
	}
	if got := GetIntOr(m, "f64_ovf", -1); got != -1 {
		t.Fatalf("GetIntOr(f64_ovf) = %d, want -1", got)
	}
	if got := GetIntOr(m, "jnum", -1); got != 99 {
		t.Fatalf("GetIntOr(jnum) = %d, want 99", got)
	}
	if got := GetIntOr(m, "jnum_bad", -1); got != -1 {
		t.Fatalf("GetIntOr(jnum_bad) = %d, want -1", got)
	}
	if got := GetIntOr(m, "str_num", -1); got != 42 {
		t.Fatalf("GetIntOr(str_num) = %d, want 42", got)
	}
	if got := GetIntOr(m, "str_bad", -1); got != -1 {
		t.Fatalf("GetIntOr(str_bad) = %d, want -1", got)
	}
	if got := GetIntOr(m, "non_num", -1); got != -1 {
		t.Fatalf("GetIntOr(non_num) = %d, want -1", got)
	}
	if got := GetIntOr(nil, "i", -5); got != -5 {
		t.Fatalf("GetIntOr(nil) = %d, want -5", got)
	}

	// getInt64: all numeric/string branches
	if got := GetInt64Or(m, "i", -1); got != 7 {
		t.Fatalf("GetInt64Or(i) = %d, want 7", got)
	}
	if got := GetInt64Or(m, "i32", -1); got != 32 {
		t.Fatalf("GetInt64Or(i32) = %d, want 32", got)
	}
	if got := GetInt64Or(m, "i64", -1); got != 64 {
		t.Fatalf("GetInt64Or(i64) = %d, want 64", got)
	}
	if got := GetInt64Or(m, "f32", -1); got != 3 {
		t.Fatalf("GetInt64Or(f32) = %d, want 3", got)
	}
	if got := GetInt64Or(m, "f64", -1); got != 4 {
		t.Fatalf("GetInt64Or(f64) = %d, want 4", got)
	}
	if got := GetInt64Or(m, "jnum", -1); got != 99 {
		t.Fatalf("GetInt64Or(jnum) = %d, want 99", got)
	}
	if got := GetInt64Or(m, "str_num", -1); got != 42 {
		t.Fatalf("GetInt64Or(str_num) = %d, want 42", got)
	}
	if got := GetInt64Or(m, "non_num", -1); got != -1 {
		t.Fatalf("GetInt64Or(non_num) = %d, want -1", got)
	}
	if got := GetInt64Or(nil, "i", -9); got != -9 {
		t.Fatalf("GetInt64Or(nil) = %d, want -9", got)
	}

	// GetStringOr, GetStringSlice, GetSlice, GetMap, GetBoolOr, GetTime
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	typed := map[string]any{
		"stringer":     testStringer("hello"),
		"non_str":      123,
		"str_slice":    []string{"a", "b"},
		"any_slice":    []any{nil, "x", 9},
		"empty_str":    "",
		"single_str":   "one",
		"sub_map":      map[string]any{"k": "v"},
		"b_true":       true,
		"b_str":        "true",
		"b_str_bad":    "maybe",
		"b_int":        int(1),
		"b_int64":      int64(0),
		"b_other":      struct{}{},
		"t_val":        now,
		"t_nano":       "2026-12-06T10:00:00.123456Z",
		"t_rfc":        "2026-12-06T10:00:00Z",
		"t_bad":        "not-a-time",
		"t_other":      42,
		"kind":         "backlog_item",
		"status":       "in_progress",
		"id":           "BLI-1",
		"title":        "Test Title",
		"namespace_id": "zqk:kernel",
	}

	if got := GetStringOr(typed, "stringer", "fb"); got != "hello" {
		t.Fatalf("GetStringOr(stringer) = %q, want hello", got)
	}
	if got := GetStringOr(typed, "non_str", "fb"); got != "fb" {
		t.Fatalf("GetStringOr(non_str) = %q, want fb", got)
	}
	if got := GetStringSlice(typed, "str_slice"); len(got) != 2 || got[0] != "a" {
		t.Fatalf("GetStringSlice(str_slice) = %v", got)
	}
	if got := GetStringSlice(typed, "any_slice"); len(got) != 2 || got[0] != "x" || got[1] != "9" {
		t.Fatalf("GetStringSlice(any_slice) = %v", got)
	}
	if got := GetStringSlice(typed, "empty_str"); got != nil {
		t.Fatalf("GetStringSlice(empty_str) = %v, want nil", got)
	}
	if got := GetStringSlice(typed, "single_str"); len(got) != 1 || got[0] != "one" {
		t.Fatalf("GetStringSlice(single_str) = %v", got)
	}
	if got := GetStringSlice(typed, "non_str"); got != nil {
		t.Fatalf("GetStringSlice(non_str) = %v, want nil", got)
	}
	if got := GetSlice(typed, "any_slice"); len(got) != 3 {
		t.Fatalf("GetSlice(any_slice) = %v", got)
	}
	if got := GetSlice(typed, "non_str"); got != nil {
		t.Fatalf("GetSlice(non_str) = %v, want nil", got)
	}
	if got := GetSlice(nil, "any_slice"); got != nil {
		t.Fatalf("GetSlice(nil) = %v, want nil", got)
	}
	if got := GetMap(typed, "sub_map"); got["k"] != "v" {
		t.Fatalf("GetMap(sub_map) = %v", got)
	}
	if got := GetMap(typed, "non_str"); got != nil {
		t.Fatalf("GetMap(non_str) = %v, want nil", got)
	}
	if got := GetBoolOr(typed, "b_true", false); !got {
		t.Fatal("GetBoolOr(b_true) = false")
	}
	if got := GetBoolOr(typed, "b_str", false); !got {
		t.Fatal("GetBoolOr(b_str) = false")
	}
	if got := GetBoolOr(typed, "b_str_bad", true); !got {
		t.Fatal("GetBoolOr(b_str_bad) = false, want fallback true")
	}
	if got := GetBoolOr(typed, "b_int", false); !got {
		t.Fatal("GetBoolOr(b_int) = false")
	}
	if got := GetBoolOr(typed, "b_int64", true); got {
		t.Fatal("GetBoolOr(b_int64) = true, want false")
	}
	if got := GetBoolOr(typed, "b_other", true); !got {
		t.Fatal("GetBoolOr(b_other) = false, want fallback true")
	}
	if _, ok := GetTime(typed, "t_val"); !ok {
		t.Fatal("GetTime(t_val) = false")
	}
	if _, ok := GetTime(typed, "t_nano"); !ok {
		t.Fatal("GetTime(t_nano) = false")
	}
	if _, ok := GetTime(typed, "t_rfc"); !ok {
		t.Fatal("GetTime(t_rfc) = false")
	}
	if _, ok := GetTime(typed, "t_bad"); ok {
		t.Fatal("GetTime(t_bad) = true")
	}
	if _, ok := GetTime(typed, "t_other"); ok {
		t.Fatal("GetTime(t_other) = true")
	}
	if _, ok := GetTime(nil, "t_val"); ok {
		t.Fatal("GetTime(nil) = true")
	}

	// Nil map Set / SetStatus no-op.
	SetStatus(nil, "complete")
	Set(nil, "k", "v")

	// Inspector fluent wrappers.
	ins := Wrap(typed)
	if ins.IsNil() || ins.Raw() == nil {
		t.Fatal("Wrap(typed) unexpectedly nil")
	}
	if ins.ID() != "BLI-1" || ins.Kind() != "backlog_item" || !ins.IsKind("BACKLOG_ITEM") ||
		ins.Title() != "Test Title" || ins.Status() != "in_progress" || ins.Namespace() != "zqk:kernel" ||
		!ins.IsStatus("IN_PROGRESS") || !ins.InProgress() || ins.NotInProgress() {
		t.Fatalf("Inspector basic getters mismatch: id=%q kind=%q status=%q", ins.ID(), ins.Kind(), ins.Status())
	}
	_ = ins.IsTerminal()
	_ = ins.IsWorkDone()
	_ = ins.IsPreliminary()
	_ = ins.IsArchive()
	_ = ins.IsSatisfied()
	_ = ins.GetString("title")
	_ = ins.GetStringOr("missing", "fb")
	_ = ins.GetStringSlice("str_slice")
	_ = ins.GetSlice("any_slice")
	_ = ins.GetMap("sub_map")
	_ = ins.GetIntOr("b_int", 0)
	_ = ins.GetInt64Or("b_int64", 0)
	_ = ins.GetBoolOr("b_true", false)
	_, _ = ins.GetTime("t_val")
	ins.SetStatus("complete").Set("extra", "ok")
	if ins.Status() != "complete" || ins.GetString("extra") != "ok" {
		t.Fatalf("Inspector chaining failed: status=%q extra=%q", ins.Status(), ins.GetString("extra"))
	}
}
