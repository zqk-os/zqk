package storagetesting

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
)

func resolveModuleRootFromGoEnv() (string, error) {
	out, err := execwrap.Command("go", "env", "GOMOD").Output()
	if err != nil {
		return "", err
	}
	modPath := strings.TrimSpace(string(out))
	if modPath == "" || modPath == "/dev/null" {
		return "", nil
	}
	return filepath.Dir(modPath), nil
}

func moduleRootFromGoEnvWithPolicy(tb testing.TB, skipOnEmpty bool) string {
	tb.Helper()
	root, err := resolveModuleRootFromGoEnv()
	if err != nil {
		tb.Fatalf("go env GOMOD: %v", err)
	}
	if root == "" {
		if skipOnEmpty {
			tb.Skip("no module root (GOMOD empty or not in module context)")
		}
		tb.Fatal("no module root (GOMOD empty or not in module context)")
	}
	return root
}

// ModuleRootFromGoEnv returns the directory containing go.mod for the current module (`go env GOMOD`),
// skipping the test if not in a module context.
func ModuleRootFromGoEnv(tb testing.TB) string {
	tb.Helper()
	return moduleRootFromGoEnvWithPolicy(tb, true)
}

// RequireModuleRootFromGoEnv returns the directory containing go.mod for the current module (`go env GOMOD`),
// failing the test or benchmark if not in a module context.
func RequireModuleRootFromGoEnv(tb testing.TB) string {
	tb.Helper()
	return moduleRootFromGoEnvWithPolicy(tb, false)
}
