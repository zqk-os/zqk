package diskmaint

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type fakeOpenProbe struct {
	held  []string
	err   error
	calls int
}

func (f *fakeOpenProbe) OpenPaths(context.Context) (*OpenSet, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return NewOpenSet(f.held), nil
}

type scratchFixture struct {
	root      string
	removable []string
	kept      []string
}

func newScratchFixture(t *testing.T) scratchFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := scratchFixture{root: root}
	old := 30 * time.Hour
	at := func(rel string) string { return filepath.Join(root, rel) }

	writeAged(t, at("go-build111/b001/main.a"), 2048, old)
	writeAged(t, at("TestFoo123/001/data"), 1024, old)
	f.removable = []string{at("TestFoo123"), at("go-build111")}

	writeAged(t, at("go-build222/b001/old"), 10, old)
	writeAged(t, at("go-build222/b001/deep/new"), 10, time.Hour)
	writeAged(t, at("TestFoo/001/data"), 10, old)
	writeAged(t, at("zqk-test-9/home/file"), 10, old)
	writeAged(t, at("other-dir/file"), 10, old)
	writeAged(t, at("go-build444/.git"), 10, old)
	writeAged(t, at("go-build555"), 10, old)
	writeAged(t, at("linked-target/file"), 10, old)
	if err := fileutil.Symlink(at("linked-target"), at("go-build333")); err != nil {
		t.Fatal(err)
	}
	f.kept = []string{at("go-build222"), at("TestFoo"), at("zqk-test-9"), at("other-dir"), at("go-build444"), at("go-build555"), at("linked-target/file"), at("go-build333")}
	return f
}

func removedPaths(res CategoryResult) []string {
	out := make([]string, 0, len(res.Removals))
	for _, rm := range res.Removals {
		out = append(out, rm.Path)
	}
	sort.Strings(out)
	return out
}

func skipReasons(res CategoryResult) map[string]string {
	out := map[string]string{}
	for _, s := range res.Skipped {
		out[filepath.Base(s.Path)] = s.Reason
	}
	return out
}

func TestSweepScratch_RemovesOnlyStaleUnopenedMatches(t *testing.T) {
	f := newScratchFixture(t)
	probe := &fakeOpenProbe{held: []string{filepath.Join(f.root, "zqk-test-9", "home", "file")}}
	res := SweepScratch(t.Context(), ScratchRequest{
		Roots: []string{f.root}, Patterns: DefaultScratchPatterns(), Cutoff: testNow.Add(-24 * time.Hour), Probe: probe,
	})
	if got := removedPaths(res); len(got) != 2 || got[0] != f.removable[0] || got[1] != f.removable[1] {
		t.Fatalf("removed %v, want %v", got, f.removable)
	}
	for _, p := range f.removable {
		if exists(t, p) {
			t.Errorf("stale scratch kept: %s", p)
		}
	}
	for _, p := range f.kept {
		if !exists(t, p) {
			t.Errorf("protected path removed: %s", p)
		}
	}
	reasons := skipReasons(res)
	want := map[string]string{
		"zqk-test-9": SkipOpenByProcess, "go-build444": SkipGitWorktree,
		"go-build555": SkipNotDirectory, "go-build333": SkipSymlink,
	}
	for name, reason := range want {
		if reasons[name] != reason {
			t.Errorf("skip reason for %s = %q, want %q", name, reasons[name], reason)
		}
	}
	if res.Kept != 1 || probe.calls != 1 {
		t.Fatalf("kept recent = %d (want 1), probe calls = %d (want 1)", res.Kept, probe.calls)
	}
}

func TestSweepScratch_DryRunReportsSamePlanAndRemovesNothing(t *testing.T) {
	f := newScratchFixture(t)
	req := ScratchRequest{Roots: []string{f.root}, Patterns: DefaultScratchPatterns(), Cutoff: testNow.Add(-24 * time.Hour), Probe: &fakeOpenProbe{}, DryRun: true}
	dry := SweepScratch(t.Context(), req)
	for _, p := range f.removable {
		if !exists(t, p) {
			t.Fatalf("dry run removed %s", p)
		}
	}
	req.DryRun = false
	real := SweepScratch(t.Context(), req)
	if dry.Bytes != real.Bytes || len(dry.Removals) != len(real.Removals) || dry.Bytes == 0 {
		t.Fatalf("dry-run plan %d/%d differs from real %d/%d", len(dry.Removals), dry.Bytes, len(real.Removals), real.Bytes)
	}
}

func TestSweepScratch_ProbeFailureKeepsEverything(t *testing.T) {
	f := newScratchFixture(t)
	res := SweepScratch(t.Context(), ScratchRequest{
		Roots: []string{f.root}, Patterns: DefaultScratchPatterns(), Cutoff: testNow.Add(-24 * time.Hour),
		Probe: &fakeOpenProbe{err: errors.New("lsof not found")},
	})
	if len(res.Removals) != 0 || res.Error == "" {
		t.Fatalf("probe failure must remove nothing and report an error: %+v", res)
	}
	for _, p := range f.removable {
		if !exists(t, p) {
			t.Fatalf("removed %s although the open-file check failed", p)
		}
	}
	if skipReasons(res)["go-build111"] != SkipOpenCheckUnavailable {
		t.Fatalf("expected %s skip, got %v", SkipOpenCheckUnavailable, res.Skipped)
	}
}

func TestSweepScratch_NeverRemovesAncestorOfProtectedPath(t *testing.T) {
	f := newScratchFixture(t)
	protected := filepath.Join(f.root, "go-build111", "b001")
	res := SweepScratch(t.Context(), ScratchRequest{
		Roots: []string{f.root}, Patterns: DefaultScratchPatterns(), Cutoff: testNow.Add(-24 * time.Hour),
		Probe: &fakeOpenProbe{}, Protected: []string{protected},
	})
	if !exists(t, protected) || skipReasons(res)["go-build111"] != SkipProtectedPath {
		t.Fatalf("protected path handling: %+v", res.Skipped)
	}
}
