package hts

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCodecDecompressNilAndNoCallerMutation(t *testing.T) {
	t.Parallel()

	c := NewCodec(nil)
	out, err := c.Decompress(context.Background(), nil)
	if err != nil {
		t.Fatalf("Decompress(nil) failed: %v", err)
	}
	if out[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected default schema version, got %v", out[objects.FieldKeySchemaVersion])
	}

	orig := map[string]any{"id": "OBJ-1"}
	out2, err := c.Decompress(context.Background(), orig)
	if err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}
	if _, mutated := orig[objects.FieldKeySchemaVersion]; mutated {
		t.Fatal("Decompress mutated caller map in place")
	}
	if out2[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected default schema version in output, got %v", out2[objects.FieldKeySchemaVersion])
	}
}
