package id_generation

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestAllocateSequenceRangeRejectsTraversalAndBlankDir(t *testing.T) {
	dir := t.TempDir()

	if _, err := AllocateSequenceRange("   ", "AUD", 3, 1, 1, nil); err == nil {
		t.Fatal("expected error for whitespace-only dir")
	}

	traversalPrefixes := []string{
		"../escape",
		"../../etc/passwd",
		"foo/bar",
		`foo\bar`,
		"bad\x00prefix",
	}
	for _, p := range traversalPrefixes {
		if _, err := AllocateSequenceRange(dir, p, 3, 1, 1, nil); err == nil {
			t.Fatalf("expected error for traversal prefix %q, got nil", p)
		}
	}

	ids, err := AllocateSequenceRange(dir, "AUD", 3, 1, 2, nil)
	if err != nil {
		t.Fatalf("unexpected error for valid prefix: %v", err)
	}
	if len(ids) != 2 || ids[0] != "AUD-001" || ids[1] != "AUD-002" {
		t.Fatalf("unexpected ids: %v", ids)
	}
}

func TestUUIDStrategyOddLengthNilAndCancelledCtx(t *testing.T) {
	var nilStrat *UUIDStrategy
	if _, err := nilStrat.GenerateNextID(context.Background(), "backlog_item", "BLI", nil); err == nil {
		t.Fatal("expected error for nil UUIDStrategy")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	strat := NewUUIDStrategy()
	if _, err := strat.GenerateNextID(ctx, "backlog_item", "BLI", nil); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	if _, err := strat.GenerateNextID(context.Background(), "backlog_item", "   ", nil); err == nil {
		t.Fatal("expected error for whitespace-only prefix")
	}

	for _, length := range []int{1, 3, 7, 8, 9} {
		s := NewUUIDStrategyWithParams(map[string]any{"length": length})
		id, err := s.GenerateNextID(context.Background(), "backlog_item", "BLI", nil)
		if err != nil {
			t.Fatalf("length=%d unexpected error: %v", length, err)
		}
		parts := strings.SplitN(id, "-", 2)
		if len(parts) != 2 || len(parts[1]) != length {
			t.Fatalf("length=%d expected %d hex chars, got id %q", length, length, id)
		}
	}

	zeroLen := &UUIDStrategy{length: 0}
	id, err := zeroLen.GenerateNextID(context.Background(), "backlog_item", "BLI", nil)
	if err != nil {
		t.Fatalf("zero-length fallback unexpected error: %v", err)
	}
	if parts := strings.SplitN(id, "-", 2); len(parts) != 2 || len(parts[1]) != 8 {
		t.Fatalf("expected 8-char default hex, got %q", id)
	}
}

func TestGeneratorAndSequentialNilAndCtxGuards(t *testing.T) {
	var nilGen *Generator
	if _, err := nilGen.GenerateNextID(context.Background(), "backlog_item", StrategyConfig{}); err == nil {
		t.Fatal("expected error for nil Generator")
	}
	if _, err := (&Generator{}).GenerateNextID(context.Background(), "backlog_item", StrategyConfig{}); err == nil {
		t.Fatal("expected error for Generator with nil idValidator")
	}

	var nilSeq *SequentialStrategy
	if _, err := nilSeq.GenerateNextID(context.Background(), "backlog_item", "BLI", nil); err == nil {
		t.Fatal("expected error for nil SequentialStrategy")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	seq := NewSequentialStrategy()
	if _, err := seq.GenerateNextID(ctx, "backlog_item", "BLI", nil); err == nil {
		t.Fatal("expected error for cancelled context")
	}
	if _, err := seq.GenerateNextID(context.Background(), "backlog_item", "   ", nil); err == nil {
		t.Fatal("expected error for whitespace-only prefix")
	}

	zeroMinDigits := &SequentialStrategy{minDigits: 0, startAt: 1}
	id, err := zeroMinDigits.GenerateNextID(context.Background(), "backlog_item", "BLI", []string{"BLI-1", "BLI-2"})
	if err != nil {
		t.Fatalf("unexpected error for zero minDigits: %v", err)
	}
	if id != "BLI-3" {
		t.Fatalf("expected BLI-3, got %q", id)
	}
}

func TestListStrategiesDeterministicSort(t *testing.T) {
	names := ListStrategies()
	if !slices.IsSorted(names) {
		t.Fatalf("expected ListStrategies to return sorted slice, got %v", names)
	}
}

func TestNewIDQueueNilCtxDoesNotPanic(t *testing.T) {
	q := NewIDQueue(nilContext, t.TempDir(), "backlog_item", "BLI", 3, 1, 50)
	if q == nil {
		t.Fatal("expected non-nil IDQueue")
	}
	id, err := q.Pop()
	if err != nil {
		t.Fatalf("expected Pop to succeed, got %v", err)
	}
	if !strings.HasPrefix(id, "BLI-") {
		t.Fatalf("expected BLI- prefix, got %q", id)
	}
}
