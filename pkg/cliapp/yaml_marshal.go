package cli

import (
	"encoding"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	yamlMarshalerType = reflect.TypeOf((*yaml.Marshaler)(nil)).Elem()
	textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
	timeType          = reflect.TypeOf(time.Time{})
	durationType      = reflect.TypeOf(time.Duration(0))
)

// yamlMarshal encodes structured CLI output as YAML (used for --format yaml and table's structured view).
// Struct fields prefer explicit `yaml` tags, fall back to `json` tags (preserving snake_case names
// like desired_state and from_agent_id when structs only declare json tags), and otherwise fall back
// to yaml.v3's default lowercase field name. Native yaml.Marshaler, time.Time, and time.Duration
// values are preserved directly via gopkg.in/yaml.v3.
func yamlMarshal(data any) ([]byte, error) {
	if data == nil {
		return yaml.Marshal(nil)
	}
	node, err := encodeYAMLNode(reflect.ValueOf(data))
	if err != nil {
		return yaml.Marshal(data)
	}
	return yaml.Marshal(node)
}

func implementsCustomYAMLEncoding(v reflect.Value) bool {
	t := v.Type()
	if t == timeType || t == durationType {
		return true
	}
	if t.Implements(yamlMarshalerType) || t.Implements(textMarshalerType) {
		return true
	}
	if v.CanAddr() {
		pt := reflect.PointerTo(t)
		if pt.Implements(yamlMarshalerType) || pt.Implements(textMarshalerType) {
			return true
		}
	}
	return false
}

func encodeDirectYAMLNode(val any) (*yaml.Node, error) {
	var n yaml.Node
	if err := n.Encode(val); err != nil {
		return nil, err
	}
	return &n, nil
}

func encodeYAMLNode(v reflect.Value) (*yaml.Node, error) {
	if !v.IsValid() {
		return encodeDirectYAMLNode(nil)
	}

	for v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return encodeDirectYAMLNode(nil)
		}
		if implementsCustomYAMLEncoding(v) {
			return encodeDirectYAMLNode(v.Interface())
		}
		v = v.Elem()
	}

	if implementsCustomYAMLEncoding(v) {
		return encodeDirectYAMLNode(v.Interface())
	}

	switch v.Kind() {
	case reflect.Struct:
		return encodeStructYAMLNode(v)
	case reflect.Slice, reflect.Array:
		return encodeSliceYAMLNode(v)
	case reflect.Map:
		return encodeMapYAMLNode(v)
	default:
		return encodeDirectYAMLNode(v.Interface())
	}
}

func encodeSliceYAMLNode(v reflect.Value) (*yaml.Node, error) {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	if v.Kind() == reflect.Slice && v.IsNil() {
		return seq, nil
	}
	n := v.Len()
	seq.Content = make([]*yaml.Node, 0, n)
	for i := 0; i < n; i++ {
		elemNode, err := encodeYAMLNode(v.Index(i))
		if err != nil {
			return nil, err
		}
		seq.Content = append(seq.Content, elemNode)
	}
	return seq, nil
}

func encodeMapYAMLNode(v reflect.Value) (*yaml.Node, error) {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if v.IsNil() || v.Len() == 0 {
		return m, nil
	}
	keys := v.MapKeys()
	sort.Slice(keys, func(i, j int) bool {
		return fmt.Sprint(keys[i].Interface()) < fmt.Sprint(keys[j].Interface())
	})
	for _, k := range keys {
		keyNode, err := encodeYAMLNode(k)
		if err != nil {
			return nil, err
		}
		valNode, err := encodeYAMLNode(v.MapIndex(k))
		if err != nil {
			return nil, err
		}
		m.Content = append(m.Content, keyNode, valNode)
	}
	return m, nil
}

type yamlFieldSpec struct {
	name      string
	omitEmpty bool
	inline    bool
	skip      bool
}

func parseStructFieldTag(field reflect.StructField) yamlFieldSpec {
	if raw, ok := field.Tag.Lookup("yaml"); ok {
		return parseTagOptions(raw, field.Name)
	}
	if raw, ok := field.Tag.Lookup("json"); ok {
		return parseTagOptions(raw, field.Name)
	}
	if field.Anonymous {
		return yamlFieldSpec{inline: true}
	}
	return yamlFieldSpec{name: strings.ToLower(field.Name)}
}

func parseTagOptions(raw, fieldName string) yamlFieldSpec {
	if raw == "-" {
		return yamlFieldSpec{skip: true}
	}
	parts := strings.Split(raw, ",")
	spec := yamlFieldSpec{name: parts[0]}
	for _, opt := range parts[1:] {
		switch opt {
		case "omitempty":
			spec.omitEmpty = true
		case "inline":
			spec.inline = true
		}
	}
	if spec.name == "" && !spec.inline {
		spec.name = strings.ToLower(fieldName)
	}
	return spec
}

func encodeStructYAMLNode(v reflect.Value) (*yaml.Node, error) {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if err := appendStructFieldsToMapping(m, v); err != nil {
		return nil, err
	}
	return m, nil
}

func appendStructFieldsToMapping(m *yaml.Node, v reflect.Value) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := v.Field(i)
		spec := parseStructFieldTag(field)
		if spec.skip {
			continue
		}
		if spec.inline {
			embedded := fv
			for embedded.Kind() == reflect.Pointer {
				if embedded.IsNil() {
					break
				}
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				if err := appendStructFieldsToMapping(m, embedded); err != nil {
					return err
				}
				continue
			}
			if spec.name == "" {
				spec.name = strings.ToLower(field.Name)
			}
		}
		if spec.omitEmpty && isEmptyYAMLValue(fv) {
			continue
		}
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: spec.name}
		valNode, err := encodeYAMLNode(fv)
		if err != nil {
			return err
		}
		m.Content = append(m.Content, keyNode, valNode)
	}
	return nil
}

func isEmptyYAMLValue(v reflect.Value) bool {
	if !v.IsValid() {
		return true
	}
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return v.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return v.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return v.IsNil()
	case reflect.Struct:
		return v.IsZero()
	}
	return false
}
