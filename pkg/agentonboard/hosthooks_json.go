package agentonboard

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// hjKind classifies an order-preserving JSON node.
type hjKind int

const (
	hjScalar hjKind = iota
	hjObject
	hjArray
)

// hjNode is an order-preserving JSON tree. Scalars keep their source spelling and
// unedited containers keep their source bytes, so a round trip only re-renders the
// containers an edit touches (and their ancestors).
type hjNode struct {
	kind  hjKind
	raw   []byte
	keys  []string
	vals  []*hjNode
	src   []byte
	dirty bool
}

// hjDocument is a parsed host settings file plus the layout needed to re-emit it.
type hjDocument struct {
	root            *hjNode
	indent          string
	trailingNewline bool
}

type hjParser struct {
	dec  *json.Decoder
	data []byte
}

// parseHostSettingsJSON parses data into an order-preserving document. Empty input
// yields an empty object laid out like the files agent-onboard writes.
func parseHostSettingsJSON(data []byte) (*hjDocument, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return &hjDocument{root: newHJObject(), indent: "  ", trailingNewline: true}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	p := &hjParser{dec: dec, data: data}
	root, err := p.value()
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errfmt.Errorf("unexpected data after the top-level JSON value")
	}
	if root.kind != hjObject {
		return nil, errfmt.Errorf("top-level JSON value must be an object")
	}
	return &hjDocument{
		root:            root,
		indent:          detectJSONIndent(data),
		trailingNewline: bytes.HasSuffix(data, []byte("\n")),
	}, nil
}

func (p *hjParser) value() (*hjNode, error) {
	start := p.dec.InputOffset()
	tok, err := p.dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return &hjNode{kind: hjScalar, raw: p.source(start)}, nil
	}
	var node *hjNode
	switch delim {
	case '{':
		node, err = p.object()
	case '[':
		node, err = p.array()
	default:
		return nil, errfmt.Errorf("unexpected JSON delimiter %q", string(delim))
	}
	if err != nil {
		return nil, err
	}
	node.src = p.source(start)
	return node, nil
}

// source returns the bytes of the value that began at start, without the separators
// the decoder had not consumed yet.
func (p *hjParser) source(start int64) []byte {
	raw := bytes.TrimLeft(p.data[start:p.dec.InputOffset()], " \t\r\n:,")
	return append([]byte(nil), raw...)
}

func (p *hjParser) object() (*hjNode, error) {
	node := newHJObject()
	for p.dec.More() {
		keyTok, err := p.dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, errfmt.Errorf("object key must be a string")
		}
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		node.keys = append(node.keys, key)
		node.vals = append(node.vals, val)
	}
	return node, p.closing()
}

func (p *hjParser) array() (*hjNode, error) {
	node := &hjNode{kind: hjArray}
	for p.dec.More() {
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		node.vals = append(node.vals, val)
	}
	return node, p.closing()
}

func (p *hjParser) closing() error {
	_, err := p.dec.Token()
	return err
}

// detectJSONIndent returns the indent unit of the first indented line, or "" for a
// single-line (compact) document.
func detectJSONIndent(data []byte) string {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("{}")) {
		return "  "
	}
	idx := bytes.IndexByte(trimmed, '\n')
	if idx < 0 {
		return ""
	}
	line := trimmed[idx+1:]
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	if n == 0 {
		return "  "
	}
	return string(line[:n])
}

func newHJObject() *hjNode { return &hjNode{kind: hjObject} }

// get returns the value stored under key, or nil.
func (n *hjNode) get(key string) *hjNode {
	if n == nil || n.kind != hjObject {
		return nil
	}
	for i, k := range n.keys {
		if k == key {
			return n.vals[i]
		}
	}
	return nil
}

// set replaces key in place, or appends it when absent.
func (n *hjNode) set(key string, val *hjNode) {
	n.dirty = true
	for i, k := range n.keys {
		if k == key {
			n.vals[i] = val
			return
		}
	}
	n.keys = append(n.keys, key)
	n.vals = append(n.vals, val)
}

// prepend inserts key as the first object member.
func (n *hjNode) prepend(key string, val *hjNode) {
	n.dirty = true
	n.keys = append([]string{key}, n.keys...)
	n.vals = append([]*hjNode{val}, n.vals...)
}

// push appends an array element.
func (n *hjNode) push(val *hjNode) {
	n.dirty = true
	n.vals = append(n.vals, val)
}

// del removes key and reports whether it was present.
func (n *hjNode) del(key string) bool {
	for i, k := range n.keys {
		if k == key {
			n.dirty = true
			n.keys = append(n.keys[:i], n.keys[i+1:]...)
			n.vals = append(n.vals[:i], n.vals[i+1:]...)
			return true
		}
	}
	return false
}

// removeAt deletes array element i.
func (n *hjNode) removeAt(i int) {
	n.dirty = true
	n.vals = append(n.vals[:i], n.vals[i+1:]...)
}

// clean reports whether n and every descendant still match their source bytes.
func (n *hjNode) clean() bool {
	if n.kind == hjScalar {
		return true
	}
	if n.dirty || n.src == nil {
		return false
	}
	for _, v := range n.vals {
		if !v.clean() {
			return false
		}
	}
	return true
}

// detach drops source layout so a node moved into another document is laid out by
// that document, and respells strings without HTML escapes.
func (n *hjNode) detach() *hjNode {
	n.src, n.dirty = nil, true
	if n.kind == hjScalar && len(n.raw) > 0 && n.raw[0] == '"' {
		if raw, err := encodeJSONScalar(n.str()); err == nil {
			n.raw = raw
		}
	}
	for _, v := range n.vals {
		v.detach()
	}
	return n
}

// str decodes a string scalar; other kinds return "".
func (n *hjNode) str() string {
	if n == nil || n.kind != hjScalar {
		return ""
	}
	var s string
	if err := json.Unmarshal(n.raw, &s); err != nil {
		return ""
	}
	return s
}

// number decodes a numeric scalar.
func (n *hjNode) number() (float64, bool) {
	if n == nil || n.kind != hjScalar {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(n.raw, &f); err != nil {
		return 0, false
	}
	return f, true
}

// boolean decodes a boolean scalar.
func (n *hjNode) boolean() (value, ok bool) {
	if n == nil || n.kind != hjScalar {
		return false, false
	}
	if err := json.Unmarshal(n.raw, &value); err != nil {
		return false, false
	}
	return value, true
}

// toAny converts the node to plain Go values (json.Number for numbers).
func (n *hjNode) toAny() any {
	switch n.kind {
	case hjObject:
		m := make(map[string]any, len(n.keys))
		for i, k := range n.keys {
			m[k] = n.vals[i].toAny()
		}
		return m
	case hjArray:
		out := make([]any, 0, len(n.vals))
		for _, v := range n.vals {
			out = append(out, v.toAny())
		}
		return out
	default:
		dec := json.NewDecoder(bytes.NewReader(n.raw))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil
		}
		return v
	}
}

// hjFromAny builds a node from plain Go values; object keys are sorted, matching
// the files agent-onboard writes through encoding/json.
func hjFromAny(v any) (*hjNode, error) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		node := newHJObject()
		for _, k := range keys {
			child, err := hjFromAny(t[k])
			if err != nil {
				return nil, err
			}
			node.set(k, child)
		}
		return node, nil
	case []any:
		node := &hjNode{kind: hjArray}
		for _, item := range t {
			child, err := hjFromAny(item)
			if err != nil {
				return nil, err
			}
			node.vals = append(node.vals, child)
		}
		return node, nil
	default:
		raw, err := encodeJSONScalar(t)
		if err != nil {
			return nil, err
		}
		return &hjNode{kind: hjScalar, raw: raw}, nil
	}
}

func encodeJSONScalar(v any) ([]byte, error) {
	raw, err := encodeJSONUnescaped(v, "")
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(raw, "\n"), nil
}

// encode re-emits the document with its detected indent and trailing newline.
func (d *hjDocument) encode() ([]byte, error) {
	var buf bytes.Buffer
	if err := d.root.write(&buf, d.indent, 0); err != nil {
		return nil, err
	}
	if d.trailingNewline {
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

func (n *hjNode) write(buf *bytes.Buffer, indent string, depth int) error {
	if n.kind != hjScalar && n.clean() {
		buf.Write(n.src)
		return nil
	}
	switch n.kind {
	case hjObject:
		return n.writeContainer(buf, indent, depth, '{', '}', func(i int) error {
			key, err := encodeJSONScalar(n.keys[i])
			if err != nil {
				return err
			}
			buf.Write(key)
			buf.WriteByte(':')
			if indent != "" {
				buf.WriteByte(' ')
			}
			return n.vals[i].write(buf, indent, depth+1)
		})
	case hjArray:
		return n.writeContainer(buf, indent, depth, '[', ']', func(i int) error {
			return n.vals[i].write(buf, indent, depth+1)
		})
	default:
		buf.Write(n.raw)
		return nil
	}
}

func (n *hjNode) writeContainer(buf *bytes.Buffer, indent string, depth int, open, closeCh byte, item func(int) error) error {
	buf.WriteByte(open)
	if len(n.vals) == 0 {
		buf.WriteByte(closeCh)
		return nil
	}
	for i := range n.vals {
		if i > 0 {
			buf.WriteByte(',')
		}
		if indent != "" {
			buf.WriteByte('\n')
			buf.WriteString(strings.Repeat(indent, depth+1))
		}
		if err := item(i); err != nil {
			return err
		}
	}
	if indent != "" {
		buf.WriteByte('\n')
		buf.WriteString(strings.Repeat(indent, depth))
	}
	buf.WriteByte(closeCh)
	return nil
}
