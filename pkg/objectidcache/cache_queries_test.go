package objectidcache

import (
	"testing"
)

func TestCacheQueries_Smoke(t *testing.T) {
	// Smoke test ensuring query methods instantiate cleanly
	cache := &ObjectIDCache{}
	entries := cache.GetAll()
	// Empty map is expected for zero-value cache
	if len(entries) != 0 {
		t.Fatalf("expected empty map for zero-value cache, got %d entries", len(entries))
	}
}
