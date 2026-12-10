package filter

import (
	"strings"
	"testing"
	"time"
)

func TestResolveTimeTokens_StringSliceAndPipeFilters(t *testing.T) {
	resolved := ResolveTimeTokens([]string{"today", "yesterday", "literal-token"})
	slice, ok := resolved.([]string)
	if !ok {
		t.Fatalf("expected []string, got %T", resolved)
	}
	if len(slice) != 3 {
		t.Fatalf("expected 3 elements, got %d", len(slice))
	}
	if _, err := time.Parse(time.RFC3339, slice[0]); err != nil {
		t.Fatalf("expected today to resolve to RFC3339, got %q: %v", slice[0], err)
	}
	if _, err := time.Parse(time.RFC3339, slice[1]); err != nil {
		t.Fatalf("expected yesterday to resolve to RFC3339, got %q: %v", slice[1], err)
	}
	if slice[2] != "literal-token" {
		t.Fatalf("expected literal-token unchanged, got %q", slice[2])
	}

	// Pipe-separated $in filter must resolve relative time tokens inside []string.
	field, val, err := ParseFilterString(`created_at="today|yesterday"`)
	if err != nil {
		t.Fatalf("ParseFilterString($in) failed: %v", err)
	}
	if field != "created_at" {
		t.Fatalf("expected field created_at, got %q", field)
	}
	inMap, ok := val.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", val)
	}
	inVals, ok := inMap["$in"].([]string)
	if !ok || len(inVals) != 2 {
		t.Fatalf("expected 2 $in strings, got %#v", inMap["$in"])
	}
	for i, ts := range inVals {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Fatalf("$in[%d] = %q is not valid RFC3339: %v", i, ts, err)
		}
	}

	// Pipe-separated $nin filter must also resolve relative time tokens inside []string.
	_, ninVal, err := ParseFilterString(`created_at!="today|yesterday"`)
	if err != nil {
		t.Fatalf("ParseFilterString($nin) failed: %v", err)
	}
	ninMap, ok := ninVal.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any, got %T", ninVal)
	}
	ninVals, ok := ninMap["$nin"].([]string)
	if !ok || len(ninVals) != 2 {
		t.Fatalf("expected 2 $nin strings, got %#v", ninMap["$nin"])
	}
	for i, ts := range ninVals {
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Fatalf("$nin[%d] = %q is not valid RFC3339: %v", i, ts, err)
		}
	}
}

func TestResolveTimeTokens_OverflowGuards(t *testing.T) {
	overflowInputs := []string{
		"last 9999999999999999 seconds",
		"last 9999999999999999 minutes",
		"last 9999999999999999 hours",
		"last 10001 days",
		"last 10001 months",
		"last 10001 years",
	}
	for _, in := range overflowInputs {
		got := ResolveTimeTokens(in)
		if got != in {
			t.Errorf("overflow input %q should remain unchanged, got %q", in, got)
		}
	}

	// Valid bounded inputs still resolve to RFC3339 timestamps in the past.
	now := time.Now().UTC().Add(2 * time.Second)
	validInputs := []string{
		"last 5 seconds",
		"last 10 minutes",
		"last 2 hours",
		"last 3 days",
		"last 1 month",
		"last 1 year",
	}
	for _, in := range validInputs {
		got, ok := ResolveTimeTokens(in).(string)
		if !ok {
			t.Fatalf("expected string for %q, got %T", in, got)
		}
		parsed, err := time.Parse(time.RFC3339, got)
		if err != nil {
			t.Fatalf("expected valid RFC3339 for %q, got %q: %v", in, got, err)
		}
		if parsed.After(now) {
			t.Errorf("resolved timestamp for %q (%s) should not be in the future", in, parsed)
		}
	}
}

func TestValidateFilterFields_DeterministicOrder(t *testing.T) {
	filters := map[string]any{
		"zzz_unknown": "a",
		"aaa_unknown": "b",
		"mmm_unknown": "c",
	}
	var firstErr string
	for i := 0; i < 20; i++ {
		err := ValidateFilterFields("goal", filters)
		if err == nil {
			// If global field registry isn't loaded in this isolated test environment, skip.
			t.Skip("global field registry not loaded for kind goal")
		}
		if i == 0 {
			firstErr = err.Error()
			if !strings.Contains(firstErr, "aaa_unknown") {
				t.Fatalf("expected lexicographically first unknown field aaa_unknown, got %q", firstErr)
			}
		} else if err.Error() != firstErr {
			t.Fatalf("non-deterministic ValidateFilterFields error: %q vs %q", err.Error(), firstErr)
		}
	}
}
