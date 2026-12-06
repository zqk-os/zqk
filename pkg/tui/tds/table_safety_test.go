// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package tds

import (
	"math"
	"strings"
	"testing"
)

func TestTable_NaNInfWeightsAndNilZeroValueSafety(t *testing.T) {
	var nilTable *Table
	if nilTable.AddColumn("A", AlignLeft, 5, 1.0) != nil {
		t.Fatal("expected nil from nil Table.AddColumn")
	}
	if nilTable.AddRow("x") != nil {
		t.Fatal("expected nil from nil Table.AddRow")
	}
	if got := nilTable.Render(); got != "" {
		t.Fatalf("expected empty string from nil Table.Render, got %q", got)
	}

	// NaN and Inf weights must not cause negative strings.Repeat panic.
	tbl := NewTable(80)
	tbl.AddColumn("NaNCol", AlignLeft, 5, math.NaN())
	tbl.AddColumn("InfCol", AlignRight, 5, math.Inf(1))
	tbl.AddRow("a", "b")
	out := tbl.Render()
	if !strings.Contains(out, "NaNCol") || !strings.Contains(out, "InfCol") {
		t.Fatalf("unexpected rendered table output: %q", out)
	}

	// Zero-value Table with direct Column structs (nil dimLine/boldTitle, NaN weight) must not panic.
	zero := &Table{
		TotalWidth: 60,
		Columns: []Column{
			{Title: "Zero", MinWidth: 0, Weight: math.NaN()},
		},
		Rows: [][]string{{"val"}},
	}
	if got := zero.Render(); !strings.Contains(got, "Zero") || !strings.Contains(got, "val") {
		t.Fatalf("unexpected zero-value table render: %q", got)
	}

	// ProgressBar with NaN / +Inf / -Inf must not panic on strings.Repeat.
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if bar := ProgressBar(f, 10); bar == "" {
			t.Fatalf("expected non-empty ProgressBar for %v", f)
		}
	}
}
