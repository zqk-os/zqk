package hts

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestCodec_NilMapCloneAndCancelledCtx(t *testing.T) {
	c := NewCodec(nil)
	ctx := context.Background()

	// Decompress(nil) must not panic and must populate default schema_version.
	decompressed, err := c.Decompress(ctx, nil)
	if err != nil {
		t.Fatalf("Decompress(nil) failed: %v", err)
	}
	if decompressed[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected default schema_version, got %v", decompressed[objects.FieldKeySchemaVersion])
	}

	// Decompress must not mutate caller map.
	input := map[string]any{"id": "OBJ-1"}
	out, err := c.Decompress(ctx, input)
	if err != nil {
		t.Fatalf("Decompress failed: %v", err)
	}
	if _, mutated := input[objects.FieldKeySchemaVersion]; mutated {
		t.Fatal("Decompress must not mutate caller map")
	}
	if out[objects.FieldKeySchemaVersion] != objects.DefaultSchemaVersion {
		t.Fatalf("expected default schema_version in output, got %v", out[objects.FieldKeySchemaVersion])
	}

	// Compress without kind must return a clone, not an alias.
	noKind := map[string]any{"id": "OBJ-2"}
	comp, err := c.Compress(ctx, noKind)
	if err != nil {
		t.Fatalf("Compress failed: %v", err)
	}
	comp["id"] = "MUTATED"
	if noKind["id"] != "OBJ-2" {
		t.Fatal("Compress must return a defensive clone when kind is empty")
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Compress(cancelCtx, noKind); err == nil {
		t.Fatal("expected error for cancelled ctx in Compress")
	}
	if _, err := c.Decompress(cancelCtx, noKind); err == nil {
		t.Fatal("expected error for cancelled ctx in Decompress")
	}
}
