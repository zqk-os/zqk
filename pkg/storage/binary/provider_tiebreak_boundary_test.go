package binary

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/zqk-os/zqk/pkg/specbuilder/registry"
)

func TestBinaryStorageProvider_EqualIDKeyTieBreakerDeterministic(t *testing.T) {
	t.Parallel()

	reg := &registry.FieldRegistry{
		Fields: map[string]registry.FieldMetadata{
			"K-charlie": {ID: 7, Name: "charlie"},
			"K-alpha":   {ID: 7, Name: "alpha"},
			"K-bravo":   {ID: 7, Name: "bravo"},
			"K-first":   {ID: 2, Name: "first"},
		},
	}
	provider := NewBinaryStorageProvider(reg)
	data := map[string]any{
		"first":   "0",
		"alpha":   "a",
		"bravo":   "bb",
		"charlie": "ccc",
	}

	var expected bytes.Buffer
	writeExpectedRecord := func(id uint32, val string) {
		if err := binary.Write(&expected, binary.LittleEndian, id); err != nil {
			t.Fatalf("write expected id: %v", err)
		}
		if err := binary.Write(&expected, binary.LittleEndian, uint32(len(val))); err != nil {
			t.Fatalf("write expected len: %v", err)
		}
		if _, err := expected.Write([]byte(val)); err != nil {
			t.Fatalf("write expected val: %v", err)
		}
	}
	writeExpectedRecord(2, "0")
	writeExpectedRecord(7, "a")
	writeExpectedRecord(7, "bb")
	writeExpectedRecord(7, "ccc")

	for i := 0; i < 20; i++ {
		var actual bytes.Buffer
		if err := provider.WriteObject(&actual, data); err != nil {
			t.Fatalf("WriteObject iteration %d: %v", i, err)
		}
		if !bytes.Equal(actual.Bytes(), expected.Bytes()) {
			t.Fatalf("iteration %d: got %x, want %x", i, actual.Bytes(), expected.Bytes())
		}
	}
}
