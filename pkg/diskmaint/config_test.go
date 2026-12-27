package diskmaint

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const gib = int64(1024 * 1024 * 1024)

func writeProjectConfig(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "config")
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, name), []byte(body), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestDefaultConfig_IsSafeAndEscalating(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.Enabled {
		t.Fatal("default config must be enabled")
	}
	if len(cfg.Levels) != 3 {
		t.Fatalf("want 3 default levels, got %d", len(cfg.Levels))
	}
	for i := 1; i < len(cfg.Levels); i++ {
		prev, cur := cfg.Levels[i-1], cfg.Levels[i]
		if cur.FreeBelowBytes >= prev.FreeBelowBytes {
			t.Fatalf("level %d free_below must be lower than level %d", i, i-1)
		}
		if cur.CacheMaxAge > prev.CacheMaxAge || cur.ScratchMaxAge > prev.ScratchMaxAge {
			t.Fatalf("level %d must not be more lenient than level %d", i, i-1)
		}
	}
	if cfg.ThresholdBytes() != 20*gib {
		t.Fatalf("threshold = %d, want 20GiB", cfg.ThresholdBytes())
	}
	if cfg.Levels[2].CacheMaxAge < MinCacheMaxAge {
		t.Fatalf("strictest cache age %s is below the floor %s", cfg.Levels[2].CacheMaxAge, MinCacheMaxAge)
	}
}

func TestSelectLevel_EscalatesWithPressure(t *testing.T) {
	cfg := DefaultConfig()
	cases := []struct {
		name string
		free int64
		want int
	}{
		{"plenty of space", 100 * gib, 0},
		{"just above threshold", 20 * gib, 0},
		{"below threshold", 19 * gib, 1},
		{"below second level", 9 * gib, 2},
		{"critical", 512 * 1024 * 1024, 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, lvl := cfg.SelectLevel(tc.free, false)
			if got != tc.want || (got == 0) != (lvl == nil) {
				t.Fatalf("SelectLevel(%d) = %d, want %d", tc.free, got, tc.want)
			}
		})
	}
}

func TestSelectLevel_IgnoreThresholdRunsMildestLevel(t *testing.T) {
	cfg := DefaultConfig()
	got, lvl := cfg.SelectLevel(100*gib, true)
	if got != 1 || lvl == nil || lvl.CacheMaxAge != cfg.Levels[0].CacheMaxAge {
		t.Fatalf("ignore-threshold should select level 1, got %d %+v", got, lvl)
	}
}

func TestLoadConfig_ReadsProjectAndLocalOverrides(t *testing.T) {
	root := t.TempDir()
	writeProjectConfig(t, root, "zqk.yaml", `
maintenance:
  disk:
    levels:
      - free_below: 50GiB
        cache_max_age: 3d
        scratch_max_age: 12h
      - free_below: 5GiB
        cache_max_age: 1h
        scratch_max_age: 10m
    scratch:
      roots: ["/nonexistent/scratch"]
      patterns: ["go-build*"]
`)
	writeProjectConfig(t, root, "zqk-local.yaml", `
maintenance:
  disk:
    golangci_lint_cache:
      enabled: false
`)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ThresholdBytes() != 50*gib {
		t.Fatalf("threshold = %d, want 50GiB", cfg.ThresholdBytes())
	}
	if cfg.Levels[0].CacheMaxAge != 72*time.Hour {
		t.Fatalf("3d cache age parsed as %s", cfg.Levels[0].CacheMaxAge)
	}
	if cfg.Levels[1].CacheMaxAge != MinCacheMaxAge || cfg.Levels[1].ScratchMaxAge != MinScratchMaxAge {
		t.Fatalf("ages below the floor must be clamped, got %+v", cfg.Levels[1])
	}
	if len(cfg.Warnings) != 2 {
		t.Fatalf("want 2 clamp warnings, got %v", cfg.Warnings)
	}
	if cfg.GolangciLintCache.Enabled {
		t.Fatal("zqk-local.yaml override was not applied")
	}
	if !cfg.GoBuildCache.Enabled {
		t.Fatal("unset go_build_cache.enabled must keep its default")
	}
	if strings.Join(cfg.Scratch.Patterns, ",") != "go-build*" {
		t.Fatalf("patterns = %v", cfg.Scratch.Patterns)
	}
}

func TestLoadConfig_MissingFileUsesDefaults(t *testing.T) {
	cfg, err := LoadConfig(t.TempDir())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ThresholdBytes() != DefaultConfig().ThresholdBytes() {
		t.Fatal("missing config must fall back to defaults")
	}
}

func TestLoadConfig_RejectsInvalidValues(t *testing.T) {
	cases := map[string]string{
		"bad size":         "maintenance:\n  disk:\n    levels:\n      - free_below: lots\n        cache_max_age: 1d\n        scratch_max_age: 1d\n",
		"bad duration":     "maintenance:\n  disk:\n    levels:\n      - free_below: 1G\n        cache_max_age: soon\n        scratch_max_age: 1d\n",
		"not descending":   "maintenance:\n  disk:\n    levels:\n      - free_below: 1G\n        cache_max_age: 1d\n        scratch_max_age: 1d\n      - free_below: 2G\n        cache_max_age: 1d\n        scratch_max_age: 1d\n",
		"zero free_below":  "maintenance:\n  disk:\n    levels:\n      - free_below: 0\n        cache_max_age: 1d\n        scratch_max_age: 1d\n",
		"unsafe pattern":   "maintenance:\n  disk:\n    scratch:\n      patterns: [\"*\"]\n",
		"pattern with sep": "maintenance:\n  disk:\n    scratch:\n      patterns: [\"a/b*\"]\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeProjectConfig(t, root, "zqk.yaml", body)
			if _, err := LoadConfig(root); err == nil {
				t.Fatalf("expected an error for %s", name)
			}
		})
	}
}
