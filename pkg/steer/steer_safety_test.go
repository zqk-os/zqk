// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package steer

import (
	"context"
	"slices"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestMetabolizer_NilReceiverGuards(t *testing.T) {
	var m *Metabolizer
	if _, err := m.Metabolize(nilContext, "boost security"); err == nil {
		t.Fatal("expected error from nil Metabolizer.Metabolize")
	}
	if _, err := m.Reset(nilContext); err == nil {
		t.Fatal("expected error from nil Metabolizer.Reset")
	}
	if _, err := m.LoadState(); err == nil {
		t.Fatal("expected error from nil Metabolizer.LoadState")
	}
	if p := m.StatePath(); p == "" {
		t.Fatal("expected non-empty fallback StatePath for nil Metabolizer")
	}
}

func TestParseIntent_DeterministicOrder(t *testing.T) {
	raw := "urgently boost security reliability efficiency governance"
	first := ParseIntent(raw)
	if len(first.Dimensions) < 4 {
		t.Fatalf("expected at least 4 dimensions, got %d", len(first.Dimensions))
	}
	for i := 0; i < 50; i++ {
		got := ParseIntent(raw)
		if !slices.Equal(got.Dimensions, first.Dimensions) {
			t.Fatalf("non-deterministic Dimensions on iteration %d: got %v, want %v", i, got.Dimensions, first.Dimensions)
		}
		if !slices.Equal(got.TargetVectorIDs, first.TargetVectorIDs) {
			t.Fatalf("non-deterministic TargetVectorIDs on iteration %d: got %v, want %v", i, got.TargetVectorIDs, first.TargetVectorIDs)
		}
		if !slices.Equal(got.ExtractedKeywords, first.ExtractedKeywords) {
			t.Fatalf("non-deterministic ExtractedKeywords on iteration %d: got %v, want %v", i, got.ExtractedKeywords, first.ExtractedKeywords)
		}
	}
}
