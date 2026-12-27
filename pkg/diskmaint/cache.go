package diskmaint

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// cacheReadmeMarker opens the README that Go and golangci-lint write into
// their cache directories. A directory without it is never trimmed.
const cacheReadmeMarker = "This directory holds cached build artifacts from"

const cacheEntryHashLen = 64

// TrimCache removes Go-style cache entries (two-hex-digit subdirectories
// holding <hash>-a and <hash>-d files) whose mtime is before cutoff. Go marks
// an entry as used by refreshing its mtime, so this trims by last use the same
// way `go` trims its own cache. Other files are never touched, and missing
// entries are fine: a concurrent build treats them as cache misses.
func TrimCache(ctx context.Context, category, dir string, cutoff time.Time, dryRun bool) CategoryResult {
	res := CategoryResult{Category: category, Target: dir, DryRun: dryRun, Cutoff: cutoff}
	if err := verifyGoStyleCache(dir); err != nil {
		res.Error = err.Error()
		return res
	}
	subdirs, err := fileutil.ReadDir(dir)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	for _, sub := range subdirs {
		if ctx.Err() != nil {
			res.Error = ctx.Err().Error()
			return res
		}
		if !sub.IsDir() || !isHexName(sub.Name(), 2) {
			continue
		}
		trimCacheSubdir(&res, filepath.Join(dir, sub.Name()), cutoff, dryRun)
	}
	return res
}

func trimCacheSubdir(res *CategoryResult, subdir string, cutoff time.Time, dryRun bool) {
	entries, err := fileutil.ReadDir(subdir)
	if err != nil {
		res.Failures++
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !isCacheEntryName(e.Name()) {
			continue
		}
		info, infoErr := e.Info()
		if infoErr != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if !dryRun {
			if rmErr := fileutil.Remove(filepath.Join(subdir, e.Name())); rmErr != nil {
				if !fileutil.IsNotExist(rmErr) {
					res.Failures++
				}
				continue
			}
		}
		res.Entries++
		res.Bytes += info.Size()
	}
}

func verifyGoStyleCache(dir string) error {
	if strings.TrimSpace(dir) == "" || !filepath.IsAbs(dir) {
		return errNotGoStyleCache(dir, "path must be absolute")
	}
	data, err := fileutil.ReadFile(filepath.Join(dir, "README"))
	if err != nil {
		return errNotGoStyleCache(dir, "no README")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte(cacheReadmeMarker)) {
		return errNotGoStyleCache(dir, "README does not mark a Go-style build cache")
	}
	return nil
}

func isCacheEntryName(name string) bool {
	hash, ok := strings.CutSuffix(name, "-a")
	if !ok {
		hash, ok = strings.CutSuffix(name, "-d")
	}
	return ok && isHexName(hash, cacheEntryHashLen)
}

func isHexName(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// cacheResolver locates cache directories. Fields are injectable for tests.
type cacheResolver struct {
	getenv   func(string) string
	goEnv    func(string) (string, error)
	cacheDir func() (string, error)
}

func defaultCacheResolver() cacheResolver {
	return cacheResolver{getenv: envValue, goEnv: runGoEnv, cacheDir: fileutil.UserCacheDir}
}

// goBuild returns the Go build cache dir, or "" when it is disabled or unknown.
func (r cacheResolver) goBuild(configured string) string {
	if configured != "" {
		return configured
	}
	dir := strings.TrimSpace(r.getenv("GOCACHE"))
	if dir == "" {
		if out, err := r.goEnv("GOCACHE"); err == nil {
			dir = out
		}
	}
	if dir == "" || dir == "off" {
		return ""
	}
	return dir
}

// golangciLint returns the golangci-lint cache dir, or "" when unknown.
func (r cacheResolver) golangciLint(configured string) string {
	if configured != "" {
		return configured
	}
	if dir := strings.TrimSpace(r.getenv("GOLANGCI_LINT_CACHE")); dir != "" {
		return dir
	}
	base, err := r.cacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "golangci-lint")
}

func envValue(key string) string { return zqkenv.Get(key).Val }

func errNotGoStyleCache(dir, why string) error {
	return errfmt.Errorf("refusing to trim %q: not a Go-style build cache (%s)", dir, why)
}

func runGoEnv(key string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := execwrap.CommandContext(ctx, "go", "env", key).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
