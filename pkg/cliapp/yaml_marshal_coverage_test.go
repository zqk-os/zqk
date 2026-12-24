package cli

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type customYAMLVal struct {
	label string
}

func (c customYAMLVal) MarshalYAML() (any, error) {
	return "custom:" + c.label, nil
}

type customTextPtr struct {
	text string
}

func (c *customTextPtr) MarshalText() ([]byte, error) {
	return []byte("text:" + c.text), nil
}

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("intentional yaml marshal failure")
}

type failingMapKeyMarshaler struct {
	id string
}

func (f failingMapKeyMarshaler) String() string {
	return f.id
}

func (failingMapKeyMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("intentional map key marshal failure")
}

type EmbeddedBase struct {
	BaseID string `json:"base_id"`
}

type EmbeddedFailing struct {
	Bad failingYAMLMarshaler `yaml:"bad"`
}

func TestYAMLMarshal_NilCustomAndPointerEncodings(t *testing.T) {
	t.Parallel()

	outNil, err := yamlMarshal(nil)
	require.NoError(t, err)
	assert.Equal(t, "null\n", string(outNil))

	// Invalid reflect.Value produces null node.
	invNode, err := encodeYAMLNode(reflect.Value{})
	require.NoError(t, err)
	assert.Equal(t, "!!null", invNode.Tag)

	// Nil pointer & nil interface produce null node.
	var nilPtr *EmbeddedBase
	outNilPtr, err := yamlMarshal(nilPtr)
	require.NoError(t, err)
	assert.Equal(t, "null\n", string(outNilPtr))

	// Pointer to custom TextMarshaler, addressable struct field with pointer receiver,
	// value yaml.Marshaler, time.Time, and time.Duration.
	now := time.Date(2026, 6, 15, 10, 20, 30, 0, time.UTC)
	ptrText := &customTextPtr{text: "ptr-val"}
	payload := struct {
		ValYAML   customYAMLVal  `json:"val_yaml"`
		PtrText   *customTextPtr `json:"ptr_text"`
		AddrText  customTextPtr  `json:"addr_text"`
		Timestamp time.Time      `json:"timestamp"`
		Window    time.Duration  `json:"window"`
		NilIface  any            `json:"nil_iface"`
	}{
		ValYAML:   customYAMLVal{label: "ok"},
		PtrText:   ptrText,
		AddrText:  customTextPtr{text: "addr-val"},
		Timestamp: now,
		Window:    90 * time.Second,
		NilIface:  nil,
	}

	// Passing pointer to struct makes AddrText addressable (hits v.CanAddr() pointer-receiver path).
	pv := reflect.ValueOf(&payload).Elem().FieldByName("AddrText")
	assert.True(t, implementsCustomYAMLEncoding(pv))

	out, err := yamlMarshal(&payload)
	require.NoError(t, err)
	rendered := string(out)
	assert.Contains(t, rendered, "val_yaml: custom:ok")
	assert.Contains(t, rendered, "ptr_text: text:ptr-val")
	assert.Contains(t, rendered, "addr_text:")
	assert.Contains(t, rendered, "window: 1m30s")
	assert.Contains(t, rendered, "nil_iface: null")
}

func TestYAMLMarshal_SlicesArraysMapsAndStructTags(t *testing.T) {
	t.Parallel()

	type taggedPayload struct {
		EmbeddedBase
		InlinePtr     *EmbeddedBase `yaml:",inline"`
		NilInlinePtr  *EmbeddedBase `yaml:",inline"`
		NonStructInl  string        `yaml:",inline"`
		SkippedYAML   string        `yaml:"-"`
		SkippedJSON   string        `json:"-"`
		EmptyNameOmit string        `yaml:",omitempty"`
		unexported    string
		NilSlice      []string          `json:"nil_slice"`
		FixedArr      [2]string         `json:"fixed_arr"`
		NilMap        map[string]string `json:"nil_map"`
		SortedMap     map[string]int    `json:"sorted_map"`
	}

	in := taggedPayload{
		EmbeddedBase:  EmbeddedBase{BaseID: "BASE-1"},
		InlinePtr:     &EmbeddedBase{BaseID: "PTR-2"},
		NilInlinePtr:  nil,
		NonStructInl:  "inline-scalar",
		SkippedYAML:   "must-not-appear-yaml",
		SkippedJSON:   "must-not-appear-json",
		EmptyNameOmit: "kept",
		unexported:    "secret-private",
		NilSlice:      nil,
		FixedArr:      [2]string{"a", "b"},
		NilMap:        nil,
		SortedMap:     map[string]int{"zeta": 2, "alpha": 1},
	}

	out, err := yamlMarshal(in)
	require.NoError(t, err)
	rendered := string(out)
	assert.Contains(t, rendered, "base_id: BASE-1")
	assert.Contains(t, rendered, "base_id: PTR-2")
	assert.Contains(t, rendered, "nonstructinl: inline-scalar")
	assert.Contains(t, rendered, "emptynameomit: kept")
	assert.Contains(t, rendered, "nil_slice: []")
	assert.Contains(t, rendered, "nil_map: {}")
	assert.NotContains(t, rendered, "must-not-appear")
	assert.NotContains(t, rendered, "secret-private")
	assert.Less(t, len(rendered[:indexOf(rendered, "alpha: 1")]), len(rendered[:indexOf(rendered, "zeta: 2")]))
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return 0
}

func TestYAMLMarshal_ErrorPropagationPaths(t *testing.T) {
	t.Parallel()

	// Top-level yamlMarshal fallback path when encodeYAMLNode errors.
	_, err := yamlMarshal(failingYAMLMarshaler{})
	require.Error(t, err)

	// Slice element error propagation.
	_, err = encodeYAMLNode(reflect.ValueOf([]failingYAMLMarshaler{{}}))
	require.Error(t, err)

	// Map value error propagation.
	_, err = encodeYAMLNode(reflect.ValueOf(map[string]failingYAMLMarshaler{"k": {}}))
	require.Error(t, err)

	// Map key error propagation.
	_, err = encodeYAMLNode(reflect.ValueOf(map[failingMapKeyMarshaler]string{{id: "k1"}: "v"}))
	require.Error(t, err)

	// Struct direct field error propagation.
	_, err = encodeYAMLNode(reflect.ValueOf(struct {
		Bad failingYAMLMarshaler `yaml:"bad"`
	}{}))
	require.Error(t, err)

	// Embedded/inline struct recursive error propagation.
	_, err = encodeYAMLNode(reflect.ValueOf(struct {
		EmbeddedFailing
	}{}))
	require.Error(t, err)
}

func TestIsEmptyYAMLValue_AllKinds(t *testing.T) {
	t.Parallel()

	var (
		nilPtr   *int
		valInt   = 7
		nilIface any
		ch       = make(chan int)
	)
	type sampleStruct struct{ X int }

	cases := []struct {
		name string
		val  reflect.Value
		want bool
	}{
		{name: "invalid", val: reflect.Value{}, want: true},
		{name: "empty_string", val: reflect.ValueOf(""), want: true},
		{name: "nonempty_string", val: reflect.ValueOf("ok"), want: false},
		{name: "empty_slice", val: reflect.ValueOf([]int{}), want: true},
		{name: "empty_map", val: reflect.ValueOf(map[string]int{}), want: true},
		{name: "empty_array", val: reflect.ValueOf([0]int{}), want: true},
		{name: "bool_false", val: reflect.ValueOf(false), want: true},
		{name: "bool_true", val: reflect.ValueOf(true), want: false},
		{name: "int_zero", val: reflect.ValueOf(int64(0)), want: true},
		{name: "int_nonzero", val: reflect.ValueOf(int64(5)), want: false},
		{name: "uint_zero", val: reflect.ValueOf(uint64(0)), want: true},
		{name: "uint_nonzero", val: reflect.ValueOf(uint64(3)), want: false},
		{name: "float_zero", val: reflect.ValueOf(float64(0)), want: true},
		{name: "float_nonzero", val: reflect.ValueOf(float64(1.5)), want: false},
		{name: "nil_ptr", val: reflect.ValueOf(nilPtr), want: true},
		{name: "nonnil_ptr", val: reflect.ValueOf(&valInt), want: false},
		{name: "nil_iface", val: reflect.ValueOf(&nilIface).Elem(), want: true},
		{name: "zero_struct", val: reflect.ValueOf(sampleStruct{}), want: true},
		{name: "nonzero_struct", val: reflect.ValueOf(sampleStruct{X: 1}), want: false},
		{name: "default_chan_kind", val: reflect.ValueOf(ch), want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isEmptyYAMLValue(tc.val))
		})
	}
}
