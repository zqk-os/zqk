package strutil

import (
	"reflect"
	"testing"
)

func assertStrings(t *testing.T, name string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", name, got, want)
	}
	if (got == nil) != (want == nil) {
		t.Errorf("%s nil = %v, want nil = %v", name, got == nil, want == nil)
	}
}

func TestSortedMapKeys(t *testing.T) {
	got := SortedMapKeys(map[string]int{"c": 3, "a": 1, "b": 2}, true)
	assertStrings(t, "SortedMapKeys", got, []string{"a", "b", "c"})

	ints := SortedMapKeys(map[int]string{30: "c", 2: "a", 10: "b"}, false)
	if !reflect.DeepEqual(ints, []int{2, 10, 30}) {
		t.Errorf("SortedMapKeys(int keys) = %#v, want [2 10 30]", ints)
	}

	if empty := SortedMapKeys(map[string]int{}, true); empty != nil {
		t.Errorf("SortedMapKeys(empty, nilWhenEmpty=true) = %#v, want nil", empty)
	}
	if empty := SortedMapKeys[string, int](nil, true); empty != nil {
		t.Errorf("SortedMapKeys(nil, nilWhenEmpty=true) = %#v, want nil", empty)
	}
	empty := SortedMapKeys(map[string]int{}, false)
	if empty == nil || len(empty) != 0 {
		t.Errorf("SortedMapKeys(empty, nilWhenEmpty=false) = %#v, want empty non-nil slice", empty)
	}
	empty = SortedMapKeys[string, int](nil, false)
	if empty == nil || len(empty) != 0 {
		t.Errorf("SortedMapKeys(nil, nilWhenEmpty=false) = %#v, want empty non-nil slice", empty)
	}
}

func TestSortedStringKeys(t *testing.T) {
	got := SortedStringKeys(map[string]struct{}{"banana": {}, "Apple": {}, "apple": {}, "10": {}, "2": {}})
	assertStrings(t, "SortedStringKeys", got, []string{"10", "2", "Apple", "apple", "banana"})

	empty := SortedStringKeys(map[string]int{})
	if empty == nil || len(empty) != 0 {
		t.Errorf("SortedStringKeys(empty) = %#v, want empty non-nil slice", empty)
	}
	empty = SortedStringKeys[int](nil)
	if empty == nil || len(empty) != 0 {
		t.Errorf("SortedStringKeys(nil) = %#v, want empty non-nil slice", empty)
	}
}

func TestDedupeStrings(t *testing.T) {
	if got := DedupeStrings(nil); got != nil {
		t.Errorf("DedupeStrings(nil) = %#v, want nil", got)
	}
	single := []string{"only"}
	assertStrings(t, "DedupeStrings(single)", DedupeStrings(single), []string{"only"})

	input := []string{"b", "a", "b", "c", "a", " b", ""}
	assertStrings(t, "DedupeStrings", DedupeStrings(input), []string{"b", "a", "c", " b", ""})
	assertStrings(t, "DedupeStrings input unchanged", input, []string{"b", "a", "b", "c", "a", " b", ""})

	assertStrings(t, "DedupeStrings(all duplicates)", DedupeStrings([]string{"x", "x"}), []string{"x"})
}

func TestAppendUniqueTrimmed(t *testing.T) {
	seen := make(map[string]struct{})
	var out []string

	var added bool
	out, added = AppendUniqueTrimmed(out, seen, "  alpha  ")
	if !added {
		t.Fatal("AppendUniqueTrimmed(alpha) added = false, want true")
	}
	assertStrings(t, "AppendUniqueTrimmed first", out, []string{"alpha"})

	out, added = AppendUniqueTrimmed(out, seen, "alpha")
	if added {
		t.Fatal("AppendUniqueTrimmed(duplicate alpha) added = true, want false")
	}
	out, added = AppendUniqueTrimmed(out, seen, " \talpha\n")
	if added {
		t.Fatal("AppendUniqueTrimmed(padded duplicate alpha) added = true, want false")
	}
	assertStrings(t, "AppendUniqueTrimmed after duplicates", out, []string{"alpha"})

	for _, blank := range []string{"", "   ", "\t\n"} {
		out, added = AppendUniqueTrimmed(out, seen, blank)
		if added {
			t.Fatalf("AppendUniqueTrimmed(%q) added = true, want false", blank)
		}
	}
	assertStrings(t, "AppendUniqueTrimmed after blanks", out, []string{"alpha"})

	out, added = AppendUniqueTrimmed(out, seen, " beta ")
	if !added {
		t.Fatal("AppendUniqueTrimmed(beta) added = false, want true")
	}
	assertStrings(t, "AppendUniqueTrimmed second", out, []string{"alpha", "beta"})
	if _, ok := seen["beta"]; !ok {
		t.Error("AppendUniqueTrimmed did not record trimmed beta in seen")
	}
	if _, ok := seen[" beta "]; ok {
		t.Error("AppendUniqueTrimmed recorded untrimmed beta in seen")
	}

	preseen := map[string]struct{}{"gamma": {}}
	out, added = AppendUniqueTrimmed([]string{"existing"}, preseen, "gamma")
	if added {
		t.Fatal("AppendUniqueTrimmed(pre-seen gamma) added = true, want false")
	}
	assertStrings(t, "AppendUniqueTrimmed pre-seen", out, []string{"existing"})
}

func TestFlattenNewlines(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"plain text", "plain text"},
		{"a\nb", "a b"},
		{"a\r\nb", "a b"},
		{"a\rb", "a b"},
		{"a\r\nb\nc\rd", "a b c d"},
		{"\n\r\n\r", "   "},
	}
	for _, tt := range tests {
		if got := FlattenNewlines(tt.in); got != tt.want {
			t.Errorf("FlattenNewlines(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestEnsureV1Suffix(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"///", ""},
		{"http://localhost:11434", "http://localhost:11434/v1"},
		{"  http://localhost:11434/  ", "http://localhost:11434/v1"},
		{"http://localhost:11434/v1", "http://localhost:11434/v1"},
		{"http://localhost:11434/v1/", "http://localhost:11434/v1"},
		{"http://localhost:11434/v1/chat", "http://localhost:11434/v1/chat"},
		{"http://localhost:11434/v10", "http://localhost:11434/v10/v1"},
		{"http://localhost:11434/api", "http://localhost:11434/api/v1"},
	}
	for _, tt := range tests {
		if got := EnsureV1Suffix(tt.in); got != tt.want {
			t.Errorf("EnsureV1Suffix(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestIsHexDigits(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"0123456789", true},
		{"abcdef", true},
		{"ABCDEF", true},
		{"DeadBeef09", true},
		{"g", false},
		{"G", false},
		{"12xz", false},
		{"0x1f", false},
		{"12 34", false},
		{"-1", false},
		{"é", false},
	}
	for _, tt := range tests {
		if got := IsHexDigits(tt.in); got != tt.want {
			t.Errorf("IsHexDigits(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestContainsTraversalSegment(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"docs/readme.md", false},
		{"...", false},
		{"..hidden", false},
		{"file..name", false},
		{"..", true},
		{"../secret", true},
		{"a/../b", true},
		{"a/b/..", true},
		{`..\secret`, true},
		{`a\..\b`, true},
		{`a/b\..`, true},
		{`a\b\c`, false},
	}
	for _, tt := range tests {
		if got := ContainsTraversalSegment(tt.in); got != tt.want {
			t.Errorf("ContainsTraversalSegment(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestFormatDurationMs(t *testing.T) {
	tests := []struct {
		ms   float64
		want string
	}{
		{0, "0.00ms"},
		{0.125, "0.12ms"},
		{0.999, "1.00ms"},
		{1, "1.0ms"},
		{12.34, "12.3ms"},
		{999.94, "999.9ms"},
		{1000, "1.00s"},
		{1234, "1.23s"},
		{61230, "61.23s"},
	}
	for _, tt := range tests {
		if got := FormatDurationMs(tt.ms); got != tt.want {
			t.Errorf("FormatDurationMs(%v) = %q, want %q", tt.ms, got, tt.want)
		}
	}
}

func TestUniqueTrimmedCollector(t *testing.T) {
	c := NewUniqueTrimmedCollector(4)
	if got := c.Values(); got != nil {
		t.Errorf("new collector Values() = %#v, want nil", got)
	}

	id, added := c.Add("  first ")
	if id != "first" || !added {
		t.Errorf("Add(first) = (%q, %v), want (first, true)", id, added)
	}
	id, added = c.Add("second")
	if id != "second" || !added {
		t.Errorf("Add(second) = (%q, %v), want (second, true)", id, added)
	}
	id, added = c.Add(" first")
	if id != "first" || added {
		t.Errorf("Add(duplicate first) = (%q, %v), want (first, false)", id, added)
	}
	id, added = c.Add("   ")
	if id != "" || added {
		t.Errorf("Add(blank) = (%q, %v), want (empty, false)", id, added)
	}
	id, added = c.Add("third")
	if id != "third" || !added {
		t.Errorf("Add(third) = (%q, %v), want (third, true)", id, added)
	}
	assertStrings(t, "collector Values", c.Values(), []string{"first", "second", "third"})
}

func TestSplitCommaFilterValues(t *testing.T) {
	if got := SplitCommaFilterValues(nil, false); got != nil {
		t.Errorf("SplitCommaFilterValues(nil) = %#v, want nil", got)
	}
	if got := SplitCommaFilterValues([]string{}, true); got != nil {
		t.Errorf("SplitCommaFilterValues(empty) = %#v, want nil", got)
	}
	if got := SplitCommaFilterValues([]string{"", " , , ", ","}, false); got != nil {
		t.Errorf("SplitCommaFilterValues(only blanks) = %#v, want nil", got)
	}

	raw := []string{" Alpha, beta ", "beta,ALPHA", ", gamma,, alpha "}
	assertStrings(t, "SplitCommaFilterValues case-sensitive", SplitCommaFilterValues(raw, false), []string{"Alpha", "beta", "ALPHA", "gamma", "alpha"})
	assertStrings(t, "SplitCommaFilterValues case-insensitive", SplitCommaFilterValues(raw, true), []string{"Alpha", "beta", "gamma"})
}

func TestBoolFromAny(t *testing.T) {
	tests := []struct {
		name string
		v    any
		ok   bool
		want bool
	}{
		{"missing", true, false, false},
		{"nil", nil, true, false},
		{"bool true", true, true, true},
		{"bool false", false, true, false},
		{"string true", "true", true, true},
		{"string TRUE with spaces", " TRUE ", true, true},
		{"string one", "1", true, true},
		{"string t", "t", true, true},
		{"string false", "false", true, false},
		{"string zero", "0", true, false},
		{"invalid string", "yes", true, false},
		{"empty string", "", true, false},
		{"integer", 1, true, false},
		{"slice", []string{"true"}, true, false},
	}
	for _, tt := range tests {
		if got := BoolFromAny(tt.v, tt.ok); got != tt.want {
			t.Errorf("%s: BoolFromAny(%#v, %v) = %v, want %v", tt.name, tt.v, tt.ok, got, tt.want)
		}
	}
}

func TestCloneBytes(t *testing.T) {
	if got := CloneBytes(nil); got != nil {
		t.Errorf("CloneBytes(nil) = %#v, want nil", got)
	}
	empty := CloneBytes([]byte{})
	if empty == nil || len(empty) != 0 {
		t.Errorf("CloneBytes(empty) = %#v, want empty non-nil slice", empty)
	}

	src := []byte("payload")
	dst := CloneBytes(src)
	if string(dst) != "payload" {
		t.Errorf("CloneBytes = %q, want %q", dst, "payload")
	}
	dst[0] = 'P'
	if string(src) != "payload" {
		t.Errorf("mutating clone changed source to %q", src)
	}
	src[1] = 'X'
	if string(dst) != "Payload" {
		t.Errorf("mutating source changed clone to %q", dst)
	}
}

func TestCloneStrings(t *testing.T) {
	if got := CloneStrings(nil); got != nil {
		t.Errorf("CloneStrings(nil) = %#v, want nil", got)
	}
	empty := CloneStrings([]string{})
	if empty == nil || len(empty) != 0 {
		t.Errorf("CloneStrings(empty) = %#v, want empty non-nil slice", empty)
	}

	src := []string{"one", "two"}
	dst := CloneStrings(src)
	assertStrings(t, "CloneStrings", dst, []string{"one", "two"})
	dst[0] = "changed"
	assertStrings(t, "source after clone mutation", src, []string{"one", "two"})
	src[1] = "source"
	assertStrings(t, "clone after source mutation", dst, []string{"changed", "two"})
}

func TestStringFromMap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		m    map[string]any
		key  string
		want string
	}{
		{"nil map", nil, "k", ""},
		{"missing key", map[string]any{"other": "v"}, "k", ""},
		{"nil value", map[string]any{"k": nil}, "k", ""},
		{"blank string", map[string]any{"k": "  \t\n "}, "k", ""},
		{"trimmed string", map[string]any{"k": "  hello world  "}, "k", "hello world"},
		{"int value", map[string]any{"k": 42}, "k", "42"},
		{"bool value", map[string]any{"k": true}, "k", "true"},
	}
	for _, tt := range tests {
		if got := StringFromMap(tt.m, tt.key); got != tt.want {
			t.Errorf("%s: StringFromMap(%#v, %q) = %q, want %q", tt.name, tt.m, tt.key, got, tt.want)
		}
	}
}

func TestBoolFromMap(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		m    map[string]any
		key  string
		want bool
	}{
		{"nil map", nil, "k", false},
		{"missing key", map[string]any{"other": true}, "k", false},
		{"nil value", map[string]any{"k": nil}, "k", false},
		{"bool true", map[string]any{"k": true}, "k", true},
		{"bool false", map[string]any{"k": false}, "k", false},
		{"string true padded", map[string]any{"k": " TRUE "}, "k", true},
		{"string false", map[string]any{"k": "false"}, "k", false},
		{"malformed string fails closed", map[string]any{"k": "yes"}, "k", false},
		{"malformed int fails closed", map[string]any{"k": 1}, "k", false},
		{"malformed struct fails closed", map[string]any{"k": struct{}{}}, "k", false},
	}
	for _, tt := range tests {
		if got := BoolFromMap(tt.m, tt.key); got != tt.want {
			t.Errorf("%s: BoolFromMap(%#v, %q) = %v, want %v", tt.name, tt.m, tt.key, got, tt.want)
		}
	}
}

func TestStringSliceFromAnyAndMap(t *testing.T) {
	t.Parallel()

	var typedNil *int
	tests := []struct {
		name string
		in   any
		want []string
	}{
		{"nil", nil, nil},
		{"blank string", "   \t ", nil},
		{"single string", "  ghcr.io  ", []string{"ghcr.io"}},
		{"empty []string", []string{}, []string{}},
		{"[]string trims and skips blanks", []string{" a ", "", "  ", "b"}, []string{"a", "b"}},
		{"[]any skips nil, typed nil, <nil>, and blanks", []any{" a ", nil, typedNil, "<nil>", "  ", 42}, []string{"a", "42"}},
		{"malformed int fails closed", 123, nil},
		{"malformed map fails closed", map[string]string{"a": "b"}, nil},
		{"malformed struct fails closed", struct{}{}, nil},
	}
	for _, tt := range tests {
		got := StringSliceFromAny(tt.in)
		assertStrings(t, "StringSliceFromAny/"+tt.name, got, tt.want)
		gotMap := StringSliceFromMap(map[string]any{"k": tt.in}, "k")
		assertStrings(t, "StringSliceFromMap/"+tt.name, gotMap, tt.want)
	}
	if got := StringSliceFromMap(nil, "k"); got != nil {
		t.Errorf("StringSliceFromMap(nil, k) = %#v, want nil", got)
	}
	if got := StringSliceFromMap(map[string]any{}, "missing"); got != nil {
		t.Errorf("StringSliceFromMap(missing) = %#v, want nil", got)
	}
}

func TestContainsFold(t *testing.T) {
	t.Parallel()

	if ContainsFold(nil, "ghcr.io") {
		t.Error("ContainsFold(nil) = true, want false")
	}
	if !ContainsFold([]string{" GHCR.IO ", "docker.io"}, "  ghcr.io ") {
		t.Error("ContainsFold expected case-insensitive trimmed match")
	}
	if ContainsFold([]string{"ghcr.io"}, "quay.io") {
		t.Error("ContainsFold matched absent item")
	}
}

func TestIntFromAny(t *testing.T) {
	t.Parallel()

	valid := []struct {
		in   any
		want int
	}{
		{7, 7},
		{int64(42), 42},
		{float64(128), 128},
		{float32(64), 64},
		{" 256 ", 256},
		{"-5", -5},
	}
	for _, tc := range valid {
		got, err := IntFromAny(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("IntFromAny(%#v) = (%d, %v), want (%d, nil)", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []any{nil, "", "   ", "not-an-int", true, []int{1}, struct{}{}} {
		if _, err := IntFromAny(bad); err == nil {
			t.Errorf("IntFromAny(%#v) succeeded, want fail-closed error", bad)
		}
	}
}

func TestParseJSONOrString(t *testing.T) {
	t.Parallel()

	if got := ParseJSONOrString(""); got != "" {
		t.Errorf("ParseJSONOrString(empty) = %#v, want empty string", got)
	}
	if got := ParseJSONOrString("   "); got != "" {
		t.Errorf("ParseJSONOrString(blank) = %#v, want empty string", got)
	}
	if got := ParseJSONOrString("Hello: world"); got != "Hello: world" {
		t.Errorf("ParseJSONOrString(prose) = %#v, want raw string", got)
	}
	if got := ParseJSONOrString(`{"a":1}`); !reflect.DeepEqual(got, map[string]any{"a": float64(1)}) {
		t.Errorf("ParseJSONOrString(object) = %#v", got)
	}
	if got := ParseJSONOrString(`["x","y"]`); !reflect.DeepEqual(got, []any{"x", "y"}) {
		t.Errorf("ParseJSONOrString(array) = %#v", got)
	}
	if got := ParseJSONOrString("true"); got != true {
		t.Errorf("ParseJSONOrString(true) = %#v, want true", got)
	}
}

func TestGenerateSparkline(t *testing.T) {
	t.Parallel()

	if got := GenerateSparkline(-5); got != "[        ]" {
		t.Errorf("GenerateSparkline(-5) = %q, want empty bar", got)
	}
	if got := GenerateSparkline(0); got != "[        ]" {
		t.Errorf("GenerateSparkline(0) = %q, want empty bar", got)
	}
	if got := GenerateSparkline(8); got != "[▂▃▄▅▆▇██]" {
		t.Errorf("GenerateSparkline(8) = %q, want %q", got, "[▂▃▄▅▆▇██]")
	}
	if got := GenerateSparkline(1000); got != "[████████]" {
		t.Errorf("GenerateSparkline(1000) = %q, want %q", got, "[████████]")
	}
}
