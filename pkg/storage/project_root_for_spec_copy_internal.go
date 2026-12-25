//go:build !production
// +build !production

package storage

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storagetesting"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func moduleRootFromGoEnv(t *testing.T) string {
	t.Helper()
	return storagetesting.ModuleRootFromGoEnv(t)
}

func moduleRootFromGoEnvTB(tb testing.TB) string {
	tb.Helper()
	return storagetesting.RequireModuleRootFromGoEnv(tb)
}

// projectRootForSpecCopy returns the module root when it contains .zqk/specs/objects.
// Uses go env GOMOD instead of walking from os.Getwd so tests do not depend on cwd.
func projectRootForSpecCopy(t *testing.T) string {
	t.Helper()
	root := moduleRootFromGoEnv(t)
	specs := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if st, err := fileutil.Stat(specs); err != nil || !st.IsDir() {
		return ""
	}
	return root
}

// ProjectRootForSpecCopyForTest exposes projectRootForSpecCopy for storage_test package tests.
func ProjectRootForSpecCopyForTest(t *testing.T) string {
	return projectRootForSpecCopy(t)
}
