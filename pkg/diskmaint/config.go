// Package diskmaint keeps disk use bounded on machines where agents build and
// test Go code. It trims the Go build and golangci-lint caches by last use,
// removes stale build and test scratch that no process holds open, and reaps
// git worktrees whose agent task has ended once they are clean and merged.
//
// Work is gated by free space on the project volume: the first configured
// level is the pressure threshold, and lower free space selects stricter age
// limits. See docs/guides/DISK_MAINTENANCE_GUIDE.md.
package diskmaint

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/diskusage"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// MinCacheMaxAge is the smallest cache age limit honoured. Go refreshes an
	// entry's mtime at most once per hour, so a shorter limit could remove
	// entries that are still in use.
	MinCacheMaxAge = 2 * time.Hour
	// MinScratchMaxAge is the smallest scratch age limit honoured.
	MinScratchMaxAge = time.Hour
)

// DefaultLogPath is the removal log, relative to the project root.
var DefaultLogPath = paths.ProjectDataDir + "/" + paths.LogsDir + "/disk-maintenance.jsonl"

// Level is one escalation step: when free space is below FreeBelowBytes, the
// level's age limits apply.
type Level struct {
	FreeBelowBytes int64         `json:"free_below_bytes" yaml:"free_below_bytes"`
	CacheMaxAge    time.Duration `json:"cache_max_age" yaml:"cache_max_age"`
	ScratchMaxAge  time.Duration `json:"scratch_max_age" yaml:"scratch_max_age"`
}

// CacheConfig selects one build cache to trim. An empty Dir is auto-detected.
type CacheConfig struct {
	Enabled bool   `json:"enabled" yaml:"enabled"`
	Dir     string `json:"dir,omitempty" yaml:"dir,omitempty"`
}

// ScratchConfig selects top-level scratch entries under temp roots.
type ScratchConfig struct {
	Enabled  bool     `json:"enabled" yaml:"enabled"`
	Roots    []string `json:"roots,omitempty" yaml:"roots,omitempty"`
	Patterns []string `json:"patterns" yaml:"patterns"`
}

// WorktreeConfig controls the agent worktree reaper.
type WorktreeConfig struct {
	Enabled bool   `json:"enabled" yaml:"enabled"`
	BaseRef string `json:"base_ref,omitempty" yaml:"base_ref,omitempty"`
}

// Config is the resolved maintenance.disk section of config/zqk.yaml.
type Config struct {
	Enabled           bool           `json:"enabled" yaml:"enabled"`
	LogPath           string         `json:"log_path" yaml:"log_path"`
	Levels            []Level        `json:"levels" yaml:"levels"`
	GoBuildCache      CacheConfig    `json:"go_build_cache" yaml:"go_build_cache"`
	GolangciLintCache CacheConfig    `json:"golangci_lint_cache" yaml:"golangci_lint_cache"`
	Scratch           ScratchConfig  `json:"scratch" yaml:"scratch"`
	Worktrees         WorktreeConfig `json:"worktrees" yaml:"worktrees"`
	Warnings          []string       `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// DefaultScratchPatterns match go build work dirs, t.TempDir leftovers and zqk test homes.
func DefaultScratchPatterns() []string {
	return []string{"go-build*", "Test*[0-9]", "zqk-test-*"}
}

// DefaultConfig returns the safe defaults used when config/zqk.yaml omits a key.
func DefaultConfig() Config {
	return Config{
		Enabled: true,
		LogPath: DefaultLogPath,
		Levels: []Level{
			{FreeBelowBytes: 20 * gibibyte, CacheMaxAge: 120 * time.Hour, ScratchMaxAge: 24 * time.Hour},
			{FreeBelowBytes: 10 * gibibyte, CacheMaxAge: 48 * time.Hour, ScratchMaxAge: 6 * time.Hour},
			{FreeBelowBytes: 5 * gibibyte, CacheMaxAge: 12 * time.Hour, ScratchMaxAge: 2 * time.Hour},
		},
		GoBuildCache:      CacheConfig{Enabled: true},
		GolangciLintCache: CacheConfig{Enabled: true},
		Scratch:           ScratchConfig{Enabled: true, Patterns: DefaultScratchPatterns()},
		Worktrees:         WorktreeConfig{Enabled: true},
	}
}

const gibibyte = int64(1024 * 1024 * 1024)

// ThresholdBytes is the free-space threshold below which maintenance acts.
func (c Config) ThresholdBytes() int64 {
	if len(c.Levels) == 0 {
		return 0
	}
	return c.Levels[0].FreeBelowBytes
}

// SelectLevel returns the 1-based escalation level for freeBytes and its
// limits, or 0 and nil when free space is at or above the threshold. With
// ignoreThreshold, at least the mildest level is selected.
func (c Config) SelectLevel(freeBytes int64, ignoreThreshold bool) (int, *Level) {
	selected := 0
	for i := range c.Levels {
		if freeBytes < c.Levels[i].FreeBelowBytes {
			selected = i + 1
		}
	}
	if selected == 0 && ignoreThreshold && len(c.Levels) > 0 {
		selected = 1
	}
	if selected == 0 {
		return 0, nil
	}
	lvl := c.Levels[selected-1]
	return selected, &lvl
}

type rawLevel struct {
	FreeBelow     string `yaml:"free_below"`
	CacheMaxAge   string `yaml:"cache_max_age"`
	ScratchMaxAge string `yaml:"scratch_max_age"`
}

type rawCache struct {
	Enabled *bool   `yaml:"enabled"`
	Dir     *string `yaml:"dir"`
}

type rawDisk struct {
	Enabled           *bool      `yaml:"enabled"`
	LogPath           *string    `yaml:"log_path"`
	Levels            []rawLevel `yaml:"levels"`
	GoBuildCache      rawCache   `yaml:"go_build_cache"`
	GolangciLintCache rawCache   `yaml:"golangci_lint_cache"`
	Scratch           struct {
		Enabled  *bool    `yaml:"enabled"`
		Roots    []string `yaml:"roots"`
		Patterns []string `yaml:"patterns"`
	} `yaml:"scratch"`
	Worktrees struct {
		Enabled *bool   `yaml:"enabled"`
		BaseRef *string `yaml:"base_ref"`
	} `yaml:"worktrees"`
}

type rawFile struct {
	Maintenance struct {
		Disk rawDisk `yaml:"disk"`
	} `yaml:"maintenance"`
}

// LoadConfig reads maintenance.disk from config/zqk.yaml and then
// config/zqk-local.yaml under projectRoot; keys set in the local file win.
// Missing files leave defaults in place; malformed values are errors.
func LoadConfig(projectRoot string) (Config, error) {
	cfg := DefaultConfig()
	for _, name := range []string{paths.ZqkConfigFileName, paths.ZqkLocalConfigFileName} {
		path := filepath.Join(projectRoot, paths.ConfigDir, name)
		data, err := fileutil.ReadFile(path)
		if err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return cfg, errfmt.Newf("read %s", path).Wrap(err)
		}
		var raw rawFile
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return cfg, errfmt.Newf("parse %s", path).Wrap(err)
		}
		if err := cfg.apply(raw.Maintenance.Disk); err != nil {
			return cfg, errfmt.Newf("maintenance.disk in %s", path).Wrap(err)
		}
	}
	if err := cfg.normalize(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func (c *Config) apply(raw rawDisk) error {
	setBool(&c.Enabled, raw.Enabled)
	setString(&c.LogPath, raw.LogPath)
	applyCache(&c.GoBuildCache, raw.GoBuildCache)
	applyCache(&c.GolangciLintCache, raw.GolangciLintCache)
	setBool(&c.Scratch.Enabled, raw.Scratch.Enabled)
	if raw.Scratch.Roots != nil {
		c.Scratch.Roots = raw.Scratch.Roots
	}
	if raw.Scratch.Patterns != nil {
		c.Scratch.Patterns = raw.Scratch.Patterns
	}
	setBool(&c.Worktrees.Enabled, raw.Worktrees.Enabled)
	setString(&c.Worktrees.BaseRef, raw.Worktrees.BaseRef)
	if raw.Levels == nil {
		return nil
	}
	levels := make([]Level, 0, len(raw.Levels))
	for i, rl := range raw.Levels {
		lvl, err := parseLevel(rl)
		if err != nil {
			return errfmt.Newf("levels[%d]", i).Wrap(err)
		}
		levels = append(levels, lvl)
	}
	c.Levels = levels
	return nil
}

func parseLevel(rl rawLevel) (Level, error) {
	free, err := diskusage.ParseSize(rl.FreeBelow)
	if err != nil {
		return Level{}, errfmt.Newf("free_below %q", rl.FreeBelow).Wrap(err)
	}
	cacheAge, err := config.ParseDuration(strings.TrimSpace(rl.CacheMaxAge))
	if err != nil {
		return Level{}, errfmt.Newf("cache_max_age %q", rl.CacheMaxAge).Wrap(err)
	}
	scratchAge, err := config.ParseDuration(strings.TrimSpace(rl.ScratchMaxAge))
	if err != nil {
		return Level{}, errfmt.Newf("scratch_max_age %q", rl.ScratchMaxAge).Wrap(err)
	}
	return Level{FreeBelowBytes: free, CacheMaxAge: cacheAge, ScratchMaxAge: scratchAge}, nil
}

func applyCache(dst *CacheConfig, raw rawCache) {
	setBool(&dst.Enabled, raw.Enabled)
	setString(&dst.Dir, raw.Dir)
}

func setBool(dst *bool, v *bool) {
	if v != nil {
		*dst = *v
	}
}

func setString(dst *string, v *string) {
	if v != nil {
		*dst = strings.TrimSpace(*v)
	}
}

func (c *Config) normalize() error {
	if strings.TrimSpace(c.LogPath) == "" {
		c.LogPath = DefaultLogPath
	}
	for i := range c.Levels {
		lvl := &c.Levels[i]
		if lvl.FreeBelowBytes <= 0 {
			return errfmt.Errorf("maintenance.disk levels[%d]: free_below must be greater than zero", i)
		}
		if i > 0 && lvl.FreeBelowBytes >= c.Levels[i-1].FreeBelowBytes {
			return errfmt.Errorf("maintenance.disk levels[%d]: free_below must be lower than the previous level", i)
		}
		if lvl.CacheMaxAge < MinCacheMaxAge {
			c.Warnings = append(c.Warnings, fmt.Sprintf("levels[%d] cache_max_age %s raised to the %s floor", i, lvl.CacheMaxAge, MinCacheMaxAge))
			lvl.CacheMaxAge = MinCacheMaxAge
		}
		if lvl.ScratchMaxAge < MinScratchMaxAge {
			c.Warnings = append(c.Warnings, fmt.Sprintf("levels[%d] scratch_max_age %s raised to the %s floor", i, lvl.ScratchMaxAge, MinScratchMaxAge))
			lvl.ScratchMaxAge = MinScratchMaxAge
		}
	}
	for _, p := range c.Scratch.Patterns {
		if err := validateScratchPattern(p); err != nil {
			return err
		}
	}
	return nil
}

// validateScratchPattern rejects patterns that could match arbitrary temp entries.
func validateScratchPattern(p string) error {
	trimmed := strings.TrimSpace(p)
	if strings.ContainsAny(trimmed, `/\`) {
		return errfmt.Errorf("maintenance.disk scratch pattern %q must not contain a path separator", p)
	}
	if _, err := filepath.Match(trimmed, ""); err != nil {
		return errfmt.Newf("maintenance.disk scratch pattern %q", p).Wrap(err)
	}
	prefix := trimmed
	if i := strings.IndexAny(trimmed, "*?[\\"); i >= 0 {
		prefix = trimmed[:i]
	}
	if len(prefix) < 3 {
		return errfmt.Errorf("maintenance.disk scratch pattern %q needs a literal prefix of at least 3 characters", p)
	}
	return nil
}
