package objectget

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestParseLinkHydration_String_And_OverlayConfigs(t *testing.T) {
	cases := []struct {
		in      string
		want    LinkHydration
		wantStr string
		wantErr bool
	}{
		{"", HydrationUnspecified, "", false},
		{"  none ", HydrationNone, "none", false},
		{"off", HydrationNone, "none", false},
		{"omit", HydrationNone, "none", false},
		{"raw", HydrationNone, "none", false},
		{"lazy", HydrationLazy, "lazy", false},
		{"default", HydrationDefaultExplicit, "default", false},
		{"EAGER", HydrationEager, "eager", false},
		{"bogus", HydrationUnspecified, "", true},
	}

	for _, tc := range cases {
		got, err := ParseLinkHydration(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseLinkHydration(%q) err=%v wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseLinkHydration(%q)=%v want %v", tc.in, got, tc.want)
		}
		if !tc.wantErr && got.String() != tc.wantStr {
			t.Errorf("LinkHydration(%v).String()=%q want %q", got, got.String(), tc.wantStr)
		}
	}

	// ReferenceOverlayConfigForHydration all branches
	if cfg := ReferenceOverlayConfigForHydration(HydrationNone); !cfg.Disabled {
		t.Fatal("expected Disabled=true for HydrationNone")
	}
	if cfg := ReferenceOverlayConfigForHydration(HydrationLazy); cfg.MaxDepth != 1 {
		t.Fatalf("expected MaxDepth=1 for HydrationLazy, got %d", cfg.MaxDepth)
	}
	if cfg := ReferenceOverlayConfigForHydration(HydrationDefaultExplicit); cfg.Disabled || cfg.MaxDepth != 0 {
		t.Fatalf("unexpected HydrationDefaultExplicit config: %+v", cfg)
	}
	if cfg := ReferenceOverlayConfigForHydration(HydrationEager); cfg.MaxDepth != 4 || cfg.MaxTotalUniqueIDs != 600 {
		t.Fatalf("unexpected HydrationEager config: %+v", cfg)
	}
	if cfg := ReferenceOverlayConfigForHydration(HydrationUnspecified); cfg.Disabled {
		t.Fatalf("unexpected HydrationUnspecified config: %+v", cfg)
	}

	// ReferenceOverlayConfigForView all branches
	if cfg := ReferenceOverlayConfigForView(ViewMilestoneCompletionReport); cfg.MaxDepth != 1 || len(cfg.ResolveFieldKeys) != 1 {
		t.Fatalf("unexpected milestone completion view config: %+v", cfg)
	}
	if cfg := ReferenceOverlayConfigForView(ViewMilestoneProgressReport); cfg.MaxDepth != 1 {
		t.Fatalf("unexpected milestone progress view config: %+v", cfg)
	}
	if cfg := ReferenceOverlayConfigForView(ViewDefault); !cfg.Disabled {
		t.Fatal("expected ViewDefault to return Disabled=true")
	}
	if cfg := ReferenceOverlayConfigForView("custom_unknown_view"); !cfg.Disabled {
		t.Fatal("expected unknown view to return Disabled=true")
	}

	// OverlayPlanFor unknown kind/view fallback and milestone rollup
	plan := OverlayPlanFor("unknown_kind_xyz", "unknown_view_xyz", HydrationUnspecified)
	if !plan.ReferenceResolver.Disabled {
		t.Fatalf("expected disabled overlay for unknown kind/view, got %+v", plan)
	}
	msPlan := OverlayPlanFor(objects.KindMilestone, "", HydrationLazy)
	if !msPlan.ApplyChildRollupOverlay || msPlan.ReferenceResolver.MaxDepth != 1 {
		t.Fatalf("expected milestone rollup + lazy max depth 1, got %+v", msPlan)
	}
}

func TestResolvedSidecar_EdgeCasesAndRoundTrip(t *testing.T) {
	if got := ExtractOverlayFields(nil); got != nil {
		t.Fatalf("expected nil from ExtractOverlayFields(nil), got %v", got)
	}
	if got := MergeOverlayOnto(nil, map[string]any{"a": 1}); got != nil {
		t.Fatalf("expected nil from MergeOverlayOnto(nil, ...), got %v", got)
	}

	tmpRoot := t.TempDir()

	// Validation errors
	if _, err := WriteResolvedSidecar("", map[string]any{}, "lazy"); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	if _, err := WriteResolvedSidecar(tmpRoot, nil, "lazy"); err == nil {
		t.Fatal("expected error for nil object")
	}
	if _, err := WriteResolvedSidecar(tmpRoot, map[string]any{objects.FieldKeyID: "GOAL-1"}, "lazy"); err == nil {
		t.Fatal("expected error for missing kind")
	}
	if _, err := WriteResolvedSidecar(tmpRoot, map[string]any{
		objects.FieldKeyID:       "GOAL-1",
		objects.FieldKeyKind:     "goal",
		"resolved_criteria_refs": make(chan int),
	}, "lazy"); err == nil {
		t.Fatal("expected marshal error for channel in overlay")
	}

	// Read missing sidecar returns error
	if _, err := ReadResolvedSidecar(tmpRoot, "goal", "GOAL-missing"); err == nil {
		t.Fatal("expected error reading missing sidecar")
	}

	// Write + Read + Merge round-trip
	obj := map[string]any{
		objects.FieldKeyID:          "GOAL-sidecar-1",
		objects.FieldKeyKind:        "goal",
		"title":                     "Sidecar Test",
		"resolved_requirement_refs": []string{"REQ-1"},
	}
	sidecarPath, err := WriteResolvedSidecar(tmpRoot, obj, "lazy")
	if err != nil {
		t.Fatalf("WriteResolvedSidecar failed: %v", err)
	}
	loaded, err := ReadResolvedSidecar(tmpRoot, "goal", "GOAL-sidecar-1")
	if err != nil {
		t.Fatalf("ReadResolvedSidecar failed: %v", err)
	}
	if loaded.ID != "GOAL-sidecar-1" || loaded.Hydration != "lazy" {
		t.Fatalf("unexpected loaded sidecar: %+v", loaded)
	}
	merged := MergeOverlayOnto(map[string]any{"id": "GOAL-sidecar-1"}, loaded.Overlay)
	if _, ok := merged["resolved_requirement_refs"]; !ok {
		t.Fatalf("expected resolved_requirement_refs in merged map, got %v", merged)
	}

	// Corrupt sidecar triggers parse error
	if err := fileutil.WriteFile(sidecarPath, []byte("{corrupt"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResolvedSidecar(tmpRoot, "goal", "GOAL-sidecar-1"); err == nil {
		t.Fatal("expected parse error for corrupt sidecar JSON")
	}
}
