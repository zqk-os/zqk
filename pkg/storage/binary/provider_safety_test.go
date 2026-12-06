package binary

import (
	"bytes"
	"testing"

	"github.com/zqk-os/zqk/pkg/specbuilder/registry"
)

func TestBinaryStorageProvider_NilGuardsAndDeterministicOrder(t *testing.T) {
	var nilProvider *BinaryStorageProvider
	if err := nilProvider.WriteObject(new(bytes.Buffer), map[string]any{"a": 1}); err == nil {
		t.Fatal("expected error for nil provider")
	}
	if err := NewBinaryStorageProvider(nil).WriteObject(new(bytes.Buffer), map[string]any{"a": 1}); err == nil {
		t.Fatal("expected error for nil registry")
	}

	reg := &registry.FieldRegistry{
		Fields: map[string]registry.FieldMetadata{
			"F-3": {ID: 3, Name: "gamma"},
			"F-1": {ID: 1, Name: "alpha"},
			"F-2": {ID: 2, Name: "beta"},
		},
	}
	p := NewBinaryStorageProvider(reg)
	if err := p.WriteObject(nil, map[string]any{"alpha": "a"}); err == nil {
		t.Fatal("expected error for nil writer")
	}

	data := map[string]any{"alpha": "one", "beta": "two", "gamma": "three"}
	var baseline []byte
	for i := 0; i < 20; i++ {
		var buf bytes.Buffer
		if err := p.WriteObject(&buf, data); err != nil {
			t.Fatalf("WriteObject failed: %v", err)
		}
		if i == 0 {
			baseline = append([]byte(nil), buf.Bytes()...)
		} else if !bytes.Equal(baseline, buf.Bytes()) {
			t.Fatalf("WriteObject produced non-deterministic bytes on iteration %d", i)
		}
	}
}
