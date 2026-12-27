package diskmaint

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// fakeVolume returns successive free-space readings; the last one repeats.
type fakeVolume struct {
	free  []int64
	calls int
}

func (v *fakeVolume) probe(string) (int64, int64, error) {
	i := min(v.calls, len(v.free)-1)
	v.calls++
	return 100 * gib, v.free[i], nil
}

type runFixture struct {
	project string
	cache   fakeCache
	scratch scratchFixture
	vol     *fakeVolume
	opts    Options
}

func newRunFixture(t *testing.T, free ...int64) runFixture {
	t.Helper()
	f := runFixture{project: t.TempDir(), cache: newFakeGoCache(t, goCacheMarker), scratch: newScratchFixture(t)}
	cfg := DefaultConfig()
	cfg.GoBuildCache.Dir = f.cache.dir
	cfg.GolangciLintCache.Enabled = false
	cfg.Scratch.Roots = []string{f.scratch.root}
	cfg.Worktrees.Enabled = false
	f.vol = &fakeVolume{free: free}
	noEnv := cacheResolver{
		getenv:   func(string) string { return "" },
		goEnv:    func(string) (string, error) { return "", errors.New("no go env in tests") },
		cacheDir: func() (string, error) { return "", errors.New("no user cache in tests") },
	}
	f.opts = Options{
		ProjectRoot: f.project, Config: cfg, Volume: f.vol.probe, OpenFiles: &fakeOpenProbe{},
		Now: func() time.Time { return testNow }, resolver: &noEnv,
	}
	return f
}

func (f runFixture) logPath() string { return filepath.Join(f.project, DefaultLogPath) }

func readLog(t *testing.T, path string) []LogRecord {
	t.Helper()
	data, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var out []LogRecord
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		var rec LogRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("bad log line %q: %v", sc.Text(), err)
		}
		out = append(out, rec)
	}
	return out
}

func categoryResult(rep *Report, category string) CategoryResult {
	for _, c := range rep.Categories {
		if c.Category == category {
			return c
		}
	}
	return CategoryResult{}
}

func TestRun_AboveThresholdDoesNothing(t *testing.T) {
	f := newRunFixture(t, 50*gib)
	rep, err := Run(t.Context(), f.opts)
	if err != nil || rep.Level != 0 || len(rep.Categories) != 0 || rep.StillLow || rep.Err() != nil {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if exists(t, f.logPath()) || !exists(t, f.cache.old[0]) {
		t.Fatal("run above threshold must not touch anything")
	}
	f.opts.IgnoreThreshold = true
	rep, err = Run(t.Context(), f.opts)
	if err != nil || rep.Level != 1 || len(rep.Categories) != 2 {
		t.Fatalf("--ignore-threshold must run the mildest level: %+v err=%v", rep, err)
	}
}

func TestRun_EscalatesLimitsAsFreeSpaceDrops(t *testing.T) {
	for _, tc := range []struct {
		free         int64
		level, cache int
	}{{15 * gib, 1, 0}, {8 * gib, 2, 4}, {4 * gib, 3, 6}} {
		f := newRunFixture(t, tc.free, 50*gib)
		rep, err := Run(t.Context(), f.opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := categoryResult(rep, CategoryGoBuildCache).Entries; rep.Level != tc.level || got != tc.cache {
			t.Errorf("free %d GiB: level %d, cache entries %d; want %d, %d", tc.free/gib, rep.Level, got, tc.level, tc.cache)
		}
		if rep.Limits == nil || rep.FreeAfter != 50*gib || rep.StillLow {
			t.Errorf("free %d GiB: limits %+v free after %d still low %v", tc.free/gib, rep.Limits, rep.FreeAfter, rep.StillLow)
		}
	}
}

func TestRun_RealRunLogsRemovals(t *testing.T) {
	f := newRunFixture(t, 8*gib, 30*gib)
	rep, err := Run(t.Context(), f.opts)
	if err != nil || rep.LogPath != f.logPath() {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	kinds := map[string]int{}
	for _, rec := range readLog(t, f.logPath()) {
		kinds[rec.Kind]++
		if rec.RunID != rep.RunID {
			t.Errorf("log record run id %q, want %q", rec.RunID, rep.RunID)
		}
	}
	// Level 2 scratch limit is 6h: go-build111, TestFoo123 and zqk-test-9 go.
	if kinds["cache_trim"] != 1 || kinds["removal"] != 3 || kinds["run"] != 1 {
		t.Fatalf("log kinds = %v", kinds)
	}
	if rep.ReclaimedBytes != f.cache.oldBytes+categoryResult(rep, CategoryScratch).Bytes {
		t.Fatalf("reclaimed %d", rep.ReclaimedBytes)
	}
}

func TestRun_StillLowRaisesAlertAndExitCode(t *testing.T) {
	f := newRunFixture(t, 1*gib)
	rep, err := Run(t.Context(), f.opts)
	if err != nil {
		t.Fatal(err)
	}
	lowErr := rep.Err()
	if !rep.StillLow || !strings.HasPrefix(rep.Alert, "ALERT:") || rootruntime.ExitCodeFromError(lowErr) != LowSpaceExitCode {
		t.Fatalf("still low: %+v err=%v", rep, lowErr)
	}
	if recs := readLog(t, f.logPath()); recs[len(recs)-1].Alert == "" {
		t.Fatal("run summary must carry the alert")
	}
}

func TestRun_DryRunTouchesNothing(t *testing.T) {
	f := newRunFixture(t, 4*gib)
	f.opts.DryRun = true
	rep, err := Run(t.Context(), f.opts)
	if err != nil || rep.ReclaimedBytes == 0 || f.vol.calls != 1 {
		t.Fatalf("rep=%+v err=%v probes=%d", rep, err, f.vol.calls)
	}
	if rep.FreeAfter != rep.FreeBefore+rep.ReclaimedBytes || !rep.StillLow || !strings.Contains(rep.Alert, "would be") {
		t.Fatalf("dry-run projection: %+v", rep)
	}
	for _, p := range slices.Concat(f.cache.old, f.cache.recent, f.scratch.removable) {
		if !exists(t, p) {
			t.Fatalf("dry run removed %s", p)
		}
	}
	if exists(t, f.logPath()) {
		t.Fatal("dry run wrote the removal log")
	}
}

func TestRun_OnlySelectsCategoriesAndDisabledSkipsAll(t *testing.T) {
	f := newRunFixture(t, 4*gib)
	only, err := ParseOnly([]string{"scratch"})
	if err != nil {
		t.Fatal(err)
	}
	f.opts.Only, f.opts.DryRun = only, true
	rep, err := Run(t.Context(), f.opts)
	if err != nil || len(rep.Categories) != 1 || rep.Categories[0].Category != CategoryScratch {
		t.Fatalf("--only scratch: %+v err=%v", rep.Categories, err)
	}
	if _, err := ParseOnly([]string{"caches,bogus"}); err == nil {
		t.Fatal("unknown --only value must fail")
	}
	f.opts.Config.Enabled = false
	rep, err = Run(t.Context(), f.opts)
	if err != nil || len(rep.Categories) != 0 || len(rep.Warnings) == 0 {
		t.Fatalf("disabled: %+v err=%v", rep, err)
	}
}

func TestRun_TestBinaryNeverResolvesRealCachesOrTempRoot(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Worktrees.Enabled = false
	vol := &fakeVolume{free: []int64{1 * gib}}
	rep, err := Run(t.Context(), Options{
		ProjectRoot: t.TempDir(), Config: cfg, DryRun: true, Volume: vol.probe, OpenFiles: &fakeOpenProbe{},
	})
	if err != nil || len(rep.Categories) != 3 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	for _, c := range rep.Categories {
		if c.Target != "" || c.Entries != 0 {
			t.Errorf("%s resolved a real location in a test binary: %+v", c.Category, c)
		}
	}
}

func TestRun_InterruptionIsReportedNotSilent(t *testing.T) {
	f := newRunFixture(t, 8*gib, 30*gib)
	f.opts.Config.Worktrees.Enabled = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.opts.Progress = func(category string) {
		if category == CategoryScratch {
			cancel()
		}
	}
	rep, err := Run(ctx, f.opts)
	if err != nil {
		t.Fatal(err)
	}
	scratch, worktrees := categoryResult(rep, CategoryScratch), categoryResult(rep, CategoryWorktrees)
	if !strings.Contains(scratch.Error, "canceled") || scratch.Entries != 0 {
		t.Fatalf("scratch must report the interruption and remove nothing: %+v", scratch)
	}
	if worktrees.Category != CategoryWorktrees || !strings.HasPrefix(worktrees.Error, "not run") {
		t.Fatalf("categories after the interruption must be listed as not run: %+v", rep.Categories)
	}
	if !exists(t, f.scratch.removable[0]) {
		t.Fatal("interrupted sweep removed scratch")
	}
	runErr := rep.Err()
	if rep.Interrupted == "" || runErr == nil || !strings.Contains(runErr.Error(), "canceled") || rootruntime.ExitCodeFromError(runErr) == 0 {
		t.Fatalf("interrupted run must fail: interrupted=%q err=%v", rep.Interrupted, runErr)
	}
	if recs := readLog(t, f.logPath()); recs[len(recs)-1].Interrupted == "" {
		t.Fatal("run summary must record the interruption")
	}
}

func TestRun_LogAndReprobeFailuresBecomeWarnings(t *testing.T) {
	f := newRunFixture(t, 8*gib)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	f.opts.Config.LogPath = filepath.Join(blocker, "disk.jsonl")
	f.opts.Config.GoBuildCache.Dir = filepath.Join(t.TempDir(), "no-cache-here")
	probes := 0
	f.opts.Volume = func(string) (int64, int64, error) {
		if probes++; probes > 1 {
			return 0, 0, errors.New("statfs: interrupted")
		}
		return 100 * gib, 8 * gib, nil
	}
	rep, err := Run(t.Context(), f.opts)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(rep.Warnings, "\n")
	if !strings.Contains(joined, "re-measure free space: statfs: interrupted") || !strings.Contains(joined, "write removal log:") {
		t.Fatalf("warnings = %q", rep.Warnings)
	}
	if rep.LogPath != f.opts.Config.LogPath || rep.FreeAfter != 8*gib+rep.ReclaimedBytes {
		t.Fatalf("absolute log path or projected free space wrong: %+v", rep)
	}
	if c := categoryResult(rep, CategoryGoBuildCache); c.Note != "cache directory does not exist" || c.Entries != 0 {
		t.Fatalf("missing cache dir: %+v", c)
	}
}

func TestRun_WorktreeStepRefusesProjectThatIsNotACheckout(t *testing.T) {
	isolateGit(t)
	f := newRunFixture(t, 8*gib)
	f.opts.Config.Worktrees.Enabled = true
	f.opts.Only = []string{OnlyWorktrees}
	f.opts.DryRun = true
	f.opts.TaskStatus = func(context.Context, string) (string, bool, error) { return "done", true, nil }
	rep, err := Run(t.Context(), f.opts)
	if err != nil {
		t.Fatal(err)
	}
	if c := categoryResult(rep, CategoryWorktrees); len(rep.Categories) != 1 || c.Error == "" || c.Entries != 0 {
		t.Fatalf("worktree step outside a checkout must refuse: %+v", rep.Categories)
	}
}

func TestOptionsWithDefaults_UsesRealProbesButHermeticCaches(t *testing.T) {
	o := Options{}.withDefaults()
	if o.Volume == nil || o.OpenFiles == nil || o.Now == nil || o.resolver == nil {
		t.Fatalf("defaults missing: %+v", o)
	}
	if got := o.resolver.goBuild(""); got != "" {
		t.Fatalf("test binaries must not resolve the real GOCACHE, got %q", got)
	}
	total, free, err := o.Volume(t.TempDir())
	if err != nil || total <= 0 || free < 0 || free > total {
		t.Fatalf("SystemVolumeProbe = %d, %d, %v", total, free, err)
	}
	if _, _, err := SystemVolumeProbe(filepath.Join(t.TempDir(), "absent", "dir")); err == nil {
		t.Fatal("probing a missing path must fail")
	}
}

func TestReportHelpers(t *testing.T) {
	var nilReport *Report
	if nilReport.Err() != nil {
		t.Fatal("nil report has no error")
	}
	low := (&Report{StillLow: true, Alert: "ALERT: low"}).Err()
	if low == nil || low.Error() != "ALERT: low" {
		t.Fatalf("low-space error text = %v", low)
	}
	if got, err := ParseOnly([]string{" caches, ,worktrees ", ""}); err != nil || !slices.Equal(got, []string{OnlyCaches, OnlyWorktrees}) {
		t.Fatalf("ParseOnly = %v, %v", got, err)
	}
	if clampInt64(math.MaxUint64) != math.MaxInt64 || clampInt64(42) != 42 {
		t.Fatal("clampInt64 must saturate at MaxInt64")
	}
	if got := resolveLogPath("/proj", ""); got != filepath.Join("/proj", DefaultLogPath) {
		t.Fatalf("default log path = %s", got)
	}
}

func TestRun_VolumeProbeFailureIsAnError(t *testing.T) {
	f := newRunFixture(t, 4*gib)
	f.opts.Volume = func(string) (int64, int64, error) { return 0, 0, errors.New("statfs failed") }
	if _, err := Run(t.Context(), f.opts); err == nil {
		t.Fatal("expected error")
	}
	if !exists(t, f.cache.old[0]) {
		t.Fatal("nothing may be removed without a free-space reading")
	}
}
