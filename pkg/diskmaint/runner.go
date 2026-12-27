package diskmaint

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/diskusage"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Selectors accepted by Options.Only and the --only flag.
const (
	OnlyCaches    = "caches"
	OnlyScratch   = "scratch"
	OnlyWorktrees = "worktrees"
)

// LowSpaceExitCode is returned when free space stays below the threshold
// after maintenance.
const LowSpaceExitCode = 2

// VolumeProbe reports the total and free bytes of the volume holding path.
type VolumeProbe func(path string) (total, free int64, err error)

// Options configures one maintenance run. Nil probes use the real ones.
type Options struct {
	ProjectRoot     string
	Config          Config
	DryRun          bool
	IgnoreThreshold bool
	Only            []string
	Volume          VolumeProbe
	OpenFiles       OpenFileProbe
	TaskStatus      TaskStatusFunc
	Now             func() time.Time
	// Progress, when set, is called before each category runs.
	Progress func(category string)

	resolver *cacheResolver
}

// LowSpaceError reports that free space is still below the threshold.
type LowSpaceError struct{ Report *Report }

func (e *LowSpaceError) Error() string { return e.Report.Alert }

// ExitCode lets the CLI exit with LowSpaceExitCode.
func (e *LowSpaceError) ExitCode() int { return LowSpaceExitCode }

// Err returns a *LowSpaceError when the run left free space below the
// threshold, or an error naming the cause when the run was interrupted.
func (r *Report) Err() error {
	switch {
	case r == nil:
		return nil
	case r.StillLow:
		return &LowSpaceError{Report: r}
	case r.Interrupted != "":
		return errfmt.Errorf("disk maintenance interrupted before every category finished: %s", r.Interrupted)
	}
	return nil
}

// ParseOnly validates a comma-separated --only value.
func ParseOnly(values []string) ([]string, error) {
	var out []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if !slices.Contains([]string{OnlyCaches, OnlyScratch, OnlyWorktrees}, part) {
				return nil, errfmt.Errorf("unknown --only value %q (want %s, %s or %s)", part, OnlyCaches, OnlyScratch, OnlyWorktrees)
			}
			out = append(out, part)
		}
	}
	return out, nil
}

// SystemVolumeProbe measures free space with the same probe as `zqk system doctor`.
func SystemVolumeProbe(path string) (int64, int64, error) {
	rep, err := system.ProbeDiskSpace(path, system.DefaultDiskSpaceThresholds())
	if err != nil {
		return 0, 0, err
	}
	return clampInt64(rep.TotalBytes), clampInt64(rep.AvailableBytes), nil
}

func clampInt64(v uint64) int64 {
	if v > uint64(1<<63-1) {
		return 1<<63 - 1
	}
	return int64(v)
}

// Run performs one maintenance pass and returns its report. The error is for
// failures that prevented the pass; low space is reported via Report.Err.
func Run(ctx context.Context, opts Options) (*Report, error) {
	opts = opts.withDefaults()
	cfg := opts.Config
	now := opts.Now()
	rep := &Report{
		RunID: now.UTC().Format("20060102T150405Z"), DryRun: opts.DryRun, ProjectRoot: opts.ProjectRoot,
		VolumePath: opts.ProjectRoot, ThresholdBytes: cfg.ThresholdBytes(), Warnings: slices.Clone(cfg.Warnings),
	}
	if !cfg.Enabled {
		rep.Warnings = append(rep.Warnings, "maintenance.disk.enabled is false; nothing done")
		return rep, nil
	}
	total, free, err := opts.Volume(opts.ProjectRoot)
	if err != nil {
		return rep, errfmt.Errorf("measure free space: %w", err)
	}
	rep.TotalBytes, rep.FreeBefore, rep.FreeAfter = total, free, free
	rep.Level, rep.Limits = cfg.SelectLevel(free, opts.IgnoreThreshold)
	if rep.Limits == nil {
		return rep, nil
	}
	rep.Categories = runCategories(ctx, opts, *rep.Limits, now)
	for _, c := range rep.Categories {
		rep.ReclaimedBytes += c.Bytes
	}
	rep.FreeAfter = rep.FreeBefore + rep.ReclaimedBytes
	if !opts.DryRun {
		if _, after, probeErr := opts.Volume(opts.ProjectRoot); probeErr == nil {
			rep.FreeAfter = after
		} else {
			rep.Warnings = append(rep.Warnings, "re-measure free space: "+probeErr.Error())
		}
	}
	setAlert(rep)
	if ctxErr := ctx.Err(); ctxErr != nil {
		rep.Interrupted = ctxErr.Error()
	}
	if !opts.DryRun {
		rep.LogPath = resolveLogPath(opts.ProjectRoot, cfg.LogPath)
		if logErr := AppendLog(rep.LogPath, rep, now); logErr != nil {
			rep.Warnings = append(rep.Warnings, "write removal log: "+logErr.Error())
		}
	}
	return rep, nil
}

func setAlert(rep *Report) {
	if rep.FreeAfter >= rep.ThresholdBytes {
		return
	}
	rep.StillLow = true
	verb := "is"
	if rep.DryRun {
		verb = "would be"
	}
	rep.Alert = fmt.Sprintf("ALERT: free space on %s %s %s after maintenance, below the %s threshold (reclaimed %s). Free space manually; see docs/guides/DISK_MAINTENANCE_GUIDE.md",
		rep.VolumePath, verb, diskusage.FormatBytes(rep.FreeAfter), diskusage.FormatBytes(rep.ThresholdBytes), diskusage.FormatBytes(rep.ReclaimedBytes))
}

func (o Options) withDefaults() Options {
	if o.Volume == nil {
		o.Volume = SystemVolumeProbe
	}
	if o.OpenFiles == nil {
		o.OpenFiles = DefaultOpenFileProbe()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.resolver == nil {
		r := defaultCacheResolver()
		if testing.Testing() {
			r = hermeticCacheResolver()
		}
		o.resolver = &r
	}
	return o
}

// hermeticCacheResolver finds only explicitly configured caches, so test
// binaries never trim the machine's real GOCACHE or golangci-lint cache.
func hermeticCacheResolver() cacheResolver {
	errHermetic := errors.New("cache auto-detection is disabled in test binaries")
	return cacheResolver{
		getenv:   func(string) string { return "" },
		goEnv:    func(string) (string, error) { return "", errHermetic },
		cacheDir: func() (string, error) { return "", errHermetic },
	}
}

func (o Options) wants(selector string) bool {
	return len(o.Only) == 0 || slices.Contains(o.Only, selector)
}

func runCategories(ctx context.Context, opts Options, limits Level, now time.Time) []CategoryResult {
	cfg := opts.Config
	cacheCutoff := now.Add(-limits.CacheMaxAge)
	goCache := opts.resolver.goBuild(cfg.GoBuildCache.Dir)
	lintCache := opts.resolver.golangciLint(cfg.GolangciLintCache.Dir)
	steps := []struct {
		selector, category string
		enabled            bool
		run                func() CategoryResult
	}{
		{OnlyCaches, CategoryGoBuildCache, cfg.GoBuildCache.Enabled, func() CategoryResult {
			return trimConfiguredCache(ctx, CategoryGoBuildCache, goCache, cacheCutoff, opts.DryRun)
		}},
		{OnlyCaches, CategoryGolangciLintCache, cfg.GolangciLintCache.Enabled, func() CategoryResult {
			return trimConfiguredCache(ctx, CategoryGolangciLintCache, lintCache, cacheCutoff, opts.DryRun)
		}},
		{OnlyScratch, CategoryScratch, cfg.Scratch.Enabled, func() CategoryResult {
			return SweepScratch(ctx, ScratchRequest{
				Roots: scratchRoots(cfg.Scratch.Roots), Patterns: cfg.Scratch.Patterns, Cutoff: now.Add(-limits.ScratchMaxAge),
				Probe: opts.OpenFiles, DryRun: opts.DryRun,
				Protected: canonicalPaths(opts.ProjectRoot, paths.AgentWorktreeContainer(opts.ProjectRoot), goCache, lintCache),
			})
		}},
		{OnlyWorktrees, CategoryWorktrees, cfg.Worktrees.Enabled, func() CategoryResult {
			return ReapWorktrees(ctx, WorktreeRequest{
				RepoRoot: opts.ProjectRoot, BaseRef: cfg.Worktrees.BaseRef, AgentContainers: AgentWorktreeContainers(opts.ProjectRoot),
				TaskStatus: opts.TaskStatus, Probe: opts.OpenFiles, DryRun: opts.DryRun,
			})
		}},
	}
	var out []CategoryResult
	for _, s := range steps {
		if !s.enabled || !opts.wants(s.selector) {
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			out = append(out, CategoryResult{Category: s.category, DryRun: opts.DryRun, Error: "not run: " + ctxErr.Error()})
			continue
		}
		if opts.Progress != nil {
			opts.Progress(s.category)
		}
		out = append(out, s.run())
	}
	return out
}

func trimConfiguredCache(ctx context.Context, category, dir string, cutoff time.Time, dryRun bool) CategoryResult {
	if dir == "" {
		return CategoryResult{Category: category, DryRun: dryRun, Note: "cache directory not configured or disabled"}
	}
	if _, err := fileutil.Stat(dir); fileutil.IsNotExist(err) {
		return CategoryResult{Category: category, Target: dir, DryRun: dryRun, Note: "cache directory does not exist"}
	}
	return TrimCache(ctx, category, dir, cutoff, dryRun)
}

// scratchRoots defaults to TMPDIR, except in test binaries, which must
// configure roots explicitly.
func scratchRoots(configured []string) []string {
	if len(configured) > 0 {
		return configured
	}
	if testing.Testing() {
		return nil
	}
	return []string{fileutil.TempDir()}
}

func canonicalPaths(in ...string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		if strings.TrimSpace(p) != "" {
			out = append(out, canonicalPath(p))
		}
	}
	return out
}

func resolveLogPath(projectRoot, logPath string) string {
	if logPath == "" {
		logPath = DefaultLogPath
	}
	if filepath.IsAbs(logPath) {
		return logPath
	}
	return filepath.Join(projectRoot, logPath)
}
