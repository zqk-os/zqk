package execwrap

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// EnvTestSpawnDepth tracks nested Go *.test binary subprocess depth to prevent fork bombs.
	EnvTestSpawnDepth = "ZQK_TEST_SPAWN_DEPTH"
	// EnvTestMaxSpawnDepth overrides the maximum allowed Go *.test subprocess recursion depth.
	EnvTestMaxSpawnDepth = "ZQK_TEST_MAX_SPAWN_DEPTH"
	// EnvTestUnboundedResources opts into unbounded test resource usage (perf/stress runs).
	EnvTestUnboundedResources = "ZQK_TEST_UNBOUNDED_RESOURCES"

	// DefaultMaxTestSpawnDepth allows legitimate single-level TestHelperProcess subprocesses
	// (depth 0 -> 1 -> 2) while failing closed before runaway recursive fork bombs can occur.
	DefaultMaxTestSpawnDepth = 2
)

// ErrTestBinaryForkBombGuard is set on exec.Cmd.Err when a Go test binary attempts to spawn
// another Go test binary beyond the allowed recursion depth.
var ErrTestBinaryForkBombGuard = errors.New("test binary fork-bomb guard triggered")

// IsGoTestBinary reports whether exePath refers to a compiled Go test binary (*.test / *.test.exe).
func IsGoTestBinary(exePath string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(exePath)))
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

// IsTestUnboundedResourcesEnabled reports whether the operator explicitly opted into
// unbounded test resource usage (e.g. intentional perf/stress runs).
func IsTestUnboundedResourcesEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(EnvTestUnboundedResources)))
	return v == "1" || v == "true" || v == "yes"
}

// ApplyTestBinarySpawnGuard inspects cmd when spawning a Go *.test binary and:
//   - Fails closed (sets cmd.Err without forking) when ZQK_TEST_SPAWN_DEPTH >= max depth.
//   - Increments ZQK_TEST_SPAWN_DEPTH in cmd.Env so nested test binaries track their tree depth.
//
// Non-test executables are untouched with zero overhead.
func ApplyTestBinarySpawnGuard(cmd *exec.Cmd, name string) {
	if cmd == nil || !IsGoTestBinary(name) || IsTestUnboundedResourcesEnabled() {
		return
	}

	depth := parseNonNegativeEnvInt(os.Getenv(EnvTestSpawnDepth), 0)
	maxDepth := parsePositiveEnvInt(os.Getenv(EnvTestMaxSpawnDepth), DefaultMaxTestSpawnDepth)

	if depth >= maxDepth {
		cmd.Err = fmt.Errorf(
			"%w: refusing to spawn Go test binary %q at recursion depth %d (limit %d; set %s=1 for intentional stress runs)",
			ErrTestBinaryForkBombGuard,
			filepath.Base(name),
			depth,
			maxDepth,
			EnvTestUnboundedResources,
		)
		return
	}

	nextDepth := fmt.Sprintf("%s=%d", EnvTestSpawnDepth, depth+1)
	if cmd.Env == nil {
		cmd.Env = replaceOrAppendEnv(os.Environ(), EnvTestSpawnDepth, nextDepth)
	} else {
		cmd.Env = replaceOrAppendEnv(cmd.Env, EnvTestSpawnDepth, nextDepth)
	}
}

func parseNonNegativeEnvInt(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func parsePositiveEnvInt(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func replaceOrAppendEnv(env []string, key, kv string) []string {
	prefix := key + "="
	var out []string
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, kv)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, kv)
	}
	return out
}
