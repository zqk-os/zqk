package validation

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageExtraReadValidationInput(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "object.yaml")
	if err := fileutil.WriteFile(plain, []byte("id: BLI-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := readValidationInput(plain)
	if err != nil || string(data) != "id: BLI-1\n" {
		t.Fatalf("plain input = %q, err %v", data, err)
	}
	if _, err := readValidationInput(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("missing input file succeeded")
	}

	first := `{"id":"BLI-1"}`
	second := `{"id":"BLI-2","title":"second"}`
	segment := filepath.Join(dir, "segment.jsonl")
	content := first + "\n" + second + "\n"
	if err := fileutil.WriteFile(segment, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	offset := len(first) + 1
	data, err = readValidationInput(fmt.Sprintf("%s::%d", segment, offset))
	if err != nil {
		t.Fatalf("stream input: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil || decoded["id"] != "BLI-2" {
		t.Fatalf("stream object = %s, err %v", data, err)
	}

	invalidOffset := segment + "::not-a-number"
	if _, err := readValidationInput(invalidOffset); err == nil {
		t.Fatal("path with invalid offset should not exist as a file")
	}
	if _, err := readValidationInput(filepath.Join(dir, "missing.jsonl") + "::0"); err == nil {
		t.Fatal("missing segment succeeded")
	}
	if _, err := readValidationInput(fmt.Sprintf("%s::%d", segment, len(content)+10)); err == nil {
		t.Fatal("offset past end of segment succeeded")
	}
	badJSON := filepath.Join(dir, "bad.jsonl")
	if err := fileutil.WriteFile(badJSON, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readValidationInput(badJSON + "::0"); err == nil {
		t.Fatal("invalid JSON stream object succeeded")
	}

	done := make(chan struct{})
	close(done)
	if awaitNestedValidation(done, make(chan struct{})) {
		t.Fatal("completed validation reported timeout")
	}
	// An unbuffered send completes only after the timeout case has been
	// received. Closing later afterwards unblocks the wait that follows the
	// timeout, while keeping later unready while the select chooses a case.
	// Closing both channels beforehand lets select pick either case.
	timeout := make(chan struct{})
	later := make(chan struct{})
	goroutinelabels.NewGoroutine("validation_timeout_test", "signal nested validation timeout").StartSimple(func() {
		timeout <- struct{}{}
		close(later)
	})
	if !awaitNestedValidation(later, timeout) {
		t.Fatal("timed out validation did not report timeout")
	}
}

func TestReleaseCoverageExtraValidationStateCache(t *testing.T) {
	root := t.TempDir()
	cache := NewValidationStateCache(root, time.Hour)
	if err := cache.Load(); err != nil {
		t.Fatalf("load missing cache: %v", err)
	}

	now := time.Now()
	cache.Set(&ValidationState{
		ObjectID:      "BLI-1",
		ObjectKind:    "backlog_item",
		FilePath:      filepath.Join(root, "backlog", "BLI-1.yaml"),
		LastValidated: now,
		Checksum:      "sum-1",
		Issues:        []ValidationIssue{{Tier: 1, Category: "integrity"}},
	})
	cache.Set(&ValidationState{
		ObjectID:      "BLI-2",
		ObjectKind:    "backlog_item",
		FilePath:      filepath.Join(root, "backlog", "BLI-2.yaml"),
		LastValidated: now.Add(-2 * time.Hour),
	})
	cache.Set(&ValidationState{
		ObjectID:      "GOAL-1",
		ObjectKind:    "goal",
		FilePath:      filepath.Join(root, "goals", "GOAL-1.yaml"),
		LastValidated: now,
	})
	cache.Set(&ValidationState{ObjectID: strings.Repeat("X", MaxObjectIDLength+1), ObjectKind: "goal"})
	cache.Set(nil)

	if err := cache.Save(); err != nil {
		t.Fatalf("save cache: %v", err)
	}
	saved, err := fileutil.ReadFile(cache.cacheFile)
	if err != nil {
		t.Fatalf("read saved cache: %v", err)
	}
	if !strings.Contains(string(saved), "BLI-1") || strings.Contains(string(saved), strings.Repeat("X", MaxObjectIDLength+1)) {
		t.Fatalf("saved cache content unexpected:\n%s", saved)
	}

	reloaded := NewValidationStateCache(root, time.Hour)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload cache: %v", err)
	}
	state, ok := reloaded.Get("BLI-1")
	if !ok || state.Checksum != "sum-1" || !strings.HasSuffix(filepath.ToSlash(state.FilePath), "backlog/BLI-1.yaml") {
		t.Fatalf("reloaded state = %+v, found %v", state, ok)
	}
	if len(reloaded.GetByTier(1)) != 1 {
		t.Errorf("tier 1 states = %d", len(reloaded.GetByTier(1)))
	}
	if len(reloaded.GetStale()) != 1 {
		t.Errorf("stale states = %d", len(reloaded.GetStale()))
	}
	if len(reloaded.GetAll()) != 2 {
		t.Errorf("fresh states = %d", len(reloaded.GetAll()))
	}

	if err := fileutil.WriteFile(cache.cacheFile, []byte("{invalid"), 0o644); err != nil {
		t.Fatal(err)
	}
	corrupt := NewValidationStateCache(root, time.Hour)
	if err := corrupt.Load(); err != nil {
		t.Fatalf("corrupt cache load returned error: %v", err)
	}
	if _, ok := corrupt.Get("BLI-1"); ok {
		t.Error("corrupt cache restored an entry")
	}

	stale := `{"version":"2","code_checksum":"outdated-checksum","by_kind":{"goal":{"entries":[{"id":"GOAL-9"}]}}}`
	if err := fileutil.WriteFile(cache.cacheFile, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	outdated := NewValidationStateCache(root, time.Hour)
	if err := outdated.Load(); err != nil {
		t.Fatalf("outdated cache load: %v", err)
	}
	if _, ok := outdated.Get("GOAL-9"); ok {
		t.Error("cache from another code generation was loaded")
	}

	if got := commonPathPrefix(nil); got != "" {
		t.Errorf("empty prefix = %q", got)
	}
	if got := commonPathPrefix([]string{"backlog/a.yaml", "backlog/b.yaml"}); got != "backlog/" {
		t.Errorf("common prefix = %q", got)
	}
	if got := commonPathPrefix([]string{"backlog/a.yaml", "goals/b.yaml"}); got != "" {
		t.Errorf("unrelated prefix = %q", got)
	}
}
