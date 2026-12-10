// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package systempeel

import "testing"

func TestSystemInspectorAndRegistry_NilAndCloneSafety(t *testing.T) {
	var nilInspector *SystemInspector
	if _, err := nilInspector.InspectSystemPackage("cmd/zqk"); err == nil {
		t.Fatal("expected error from nil SystemInspector.InspectSystemPackage")
	}

	var nilReg *PeeledComponentRegistry
	nilReg.Register("a", &PeeledCommandMetadata{Name: "a"})
	if got, ok := nilReg.Get("a"); ok || got != nil {
		t.Fatalf("expected (nil, false) from nil registry, got (%v, %v)", got, ok)
	}
	if list := nilReg.List(); len(list) != 0 {
		t.Fatalf("expected empty list from nil registry, got %d", len(list))
	}

	// Zero-value registry and nil metadata registration must not panic in Register or List.
	reg := &PeeledComponentRegistry{}
	reg.Register("nil-entry", nil)
	meta := &PeeledCommandMetadata{
		Name:        "alpha",
		Subcommands: []string{"sub1"},
		LargeFiles:  []LargeFileReport{{BaseName: "big.go", LinesOfCode: 1200}},
	}
	reg.Register("alpha", meta)

	// Mutating caller input after Register must not mutate stored state.
	meta.Name = "mutated-input"
	meta.Subcommands[0] = "mutated-sub"

	got, ok := reg.Get("alpha")
	if !ok || got == nil {
		t.Fatal("expected alpha to be registered")
	}
	if got.Name != "alpha" || got.Subcommands[0] != "sub1" {
		t.Fatalf("input mutation leaked into registry: %+v", got)
	}

	// Mutating Get output must not mutate stored state.
	got.Name = "mutated-output"
	list := reg.List()
	if len(list) != 1 || list[0].Name != "alpha" {
		t.Fatalf("expected 1 intact item 'alpha' in List(), got %+v", list)
	}
}
