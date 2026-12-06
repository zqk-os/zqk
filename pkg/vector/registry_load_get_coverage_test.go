package vector

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRegistry_Get_Load_SaveRoundTrip_AndErrors(t *testing.T) {
	tmpRoot := t.TempDir()
	reg := NewRegistry(tmpRoot, nil)

	// Get miss on unknown vector
	if _, ok := reg.Get("VEC-NONEXISTENT"); ok {
		t.Fatal("expected ok=false for nonexistent vector")
	}

	// Register validation failure
	if err := reg.Register(Vector{ID: "BAD-PREFIX", Dimension: DimensionSecurity, PriorityRank: 50, Weight: 0.5, Threshold: 0.8}); err == nil {
		t.Fatal("expected validation error for missing VEC- prefix")
	}
	if err := reg.Register(Vector{ID: "VEC-BAD-DIM", Dimension: Dimension("unknown"), PriorityRank: 50, Weight: 0.5, Threshold: 0.8}); err == nil {
		t.Fatal("expected validation error for unknown dimension")
	}
	if err := reg.Register(Vector{ID: "VEC-BAD-RANK", Dimension: DimensionSecurity, PriorityRank: 0, Weight: 0.5, Threshold: 0.8}); err == nil {
		t.Fatal("expected validation error for rank 0")
	}
	if err := reg.Register(Vector{ID: "VEC-BAD-WEIGHT", Dimension: DimensionSecurity, PriorityRank: 50, Weight: 1.5, Threshold: 0.8}); err == nil {
		t.Fatal("expected validation error for weight > 1")
	}
	if err := reg.Register(Vector{ID: "VEC-BAD-THRESH", Dimension: DimensionSecurity, PriorityRank: 50, Weight: 0.5, Threshold: -0.1}); err == nil {
		t.Fatal("expected validation error for threshold < 0")
	}

	// Register two vectors with same PriorityRank to exercise Weight tie-breaker in List(true)
	vA := Vector{ID: "VEC-TIE-LOW", Dimension: DimensionCustom, PriorityRank: 77, Weight: 0.25, Threshold: 0.7, Description: "low weight"}
	vB := Vector{ID: "VEC-TIE-HIGH", Dimension: DimensionCustom, PriorityRank: 77, Weight: 0.90, Threshold: 0.7, Description: "high weight"}
	if err := reg.Register(vA); err != nil {
		t.Fatalf("register vA: %v", err)
	}
	if err := reg.Register(vB); err != nil {
		t.Fatalf("register vB: %v", err)
	}

	// Get hit returns isolated copy
	got, ok := reg.Get("VEC-TIE-HIGH")
	if !ok || got.Weight != 0.90 || got.Description != "high weight" {
		t.Fatalf("unexpected Get result: (%+v, %v)", got, ok)
	}

	// List(true) places VEC-TIE-HIGH before VEC-TIE-LOW
	prioritized := reg.List(true)
	posHigh, posLow := -1, -1
	for i, v := range prioritized {
		if v.ID == "VEC-TIE-HIGH" {
			posHigh = i
		}
		if v.ID == "VEC-TIE-LOW" {
			posLow = i
		}
	}
	if posHigh < 0 || posLow < 0 || posHigh >= posLow {
		t.Fatalf("expected VEC-TIE-HIGH (%d) before VEC-TIE-LOW (%d)", posHigh, posLow)
	}

	// Load on missing file returns error
	if err := reg.Load(); err == nil {
		t.Fatal("expected error loading nonexistent vectors.json")
	}

	// Save + Load round-trip into a fresh registry
	if err := reg.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	reg2 := NewRegistry(tmpRoot, nil)
	if err := reg2.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	loaded, ok := reg2.Get("VEC-TIE-HIGH")
	if !ok || loaded.PriorityRank != 77 || loaded.Weight != 0.90 {
		t.Fatalf("round-tripped vector mismatch: (%+v, %v)", loaded, ok)
	}

	// Load on malformed JSON returns unmarshal error
	if err := fileutil.WriteFile(reg2.RegistryPath(), []byte("{not-json"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := reg2.Load(); err == nil {
		t.Fatal("expected error loading malformed vectors.json")
	}

	// RegistryPath fallback when projectRoot is empty
	emptyReg := &Registry{vectors: map[string]*Vector{}}
	if p := emptyReg.RegistryPath(); !strings.HasSuffix(p, filepath.Join(paths.ProjectDataDir, "vectors.json")) {
		t.Fatalf("unexpected fallback RegistryPath: %s", p)
	}
}
