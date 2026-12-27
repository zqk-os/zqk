// Package testpackageconcurrency holds on-disk per-package concurrency policy for go-test
// run_wrapper jobs without importing pkg/testing.
package testpackageconcurrency

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	// LimitsFileName is the policy file under .zqk/state/ that lets the scheduler enforce
	// cross-process limits for any package without hardcoded paths.
	LimitsFileName = "test_package_concurrency_limits.json"
	// LegacyLimitsFileName is the retired location under .zqk/test-bundles/, read only when
	// LimitsFileName is absent.
	LegacyLimitsFileName = "package_concurrency_limits.json"
)

// LimitsFilePath returns .zqk/state/test_package_concurrency_limits.json under projectRoot.
func LimitsFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, LimitsFileName)
}

// LegacyLimitsFilePath returns .zqk/test-bundles/package_concurrency_limits.json under projectRoot.
func LegacyLimitsFilePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.TestBundlesDir, LegacyLimitsFileName)
}

type limitsFile struct {
	SchemaVersion              int            `json:"schema_version"`
	UpdatedAt                  string         `json:"updated_at"`
	MaxConcurrentJobsByPackage map[string]int `json:"max_concurrent_jobs_by_package"`
}

// NormalizePackagePath trims "./" and surrounding space for map keys and lookups.
func NormalizePackagePath(packagePath string) string {
	return strings.TrimPrefix(strings.TrimSpace(packagePath), "./")
}

func applyMinLimit(dst map[string]int, rawKey string, v int) {
	kk := NormalizePackagePath(rawKey)
	if kk == "" || v <= 0 {
		return
	}
	if v > 32 {
		v = 32
	}
	if cur, ok := dst[kk]; !ok || v < cur {
		dst[kk] = v
	}
}

// ReadLimitsMap loads max concurrent run_wrapper jobs per package from LimitsFilePath,
// falling back to LegacyLimitsFilePath only when the new file does not exist.
// Both files missing returns (nil, nil). Invalid JSON returns an error.
func ReadLimitsMap(projectRoot string) (map[string]int, error) {
	if projectRoot == "" {
		return nil, nil
	}
	p := LimitsFilePath(projectRoot)
	data, err := fileutil.ReadFile(p)
	if fileutil.IsNotExist(err) {
		p = LegacyLimitsFilePath(projectRoot)
		data, err = fileutil.ReadFile(p)
	}
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var f limitsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, errfmt.Errorf("parse %s: %w", p, err)
	}
	if f.MaxConcurrentJobsByPackage == nil {
		return map[string]int{}, nil
	}
	out := make(map[string]int, len(f.MaxConcurrentJobsByPackage))
	for k, v := range f.MaxConcurrentJobsByPackage {
		applyMinLimit(out, k, v)
	}
	return out, nil
}

// MergeLimitMaps returns a new map with per-key minimum of a and b (when both set).
// Keys present in only one map are included.
func MergeLimitMaps(a, b map[string]int) map[string]int {
	out := make(map[string]int)
	for k, v := range a {
		applyMinLimit(out, k, v)
	}
	for k, v := range b {
		applyMinLimit(out, k, v)
	}
	return out
}
