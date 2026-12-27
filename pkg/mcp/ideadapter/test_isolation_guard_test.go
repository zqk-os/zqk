package ideadapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const ideAdapterNestedDataDirLeakMsg = "FAIL: pkg/mcp/ideadapter tests created nested %s directory in package dir; isolate ProjectRoot via SetCliInitializationContext(t.TempDir())"

func TestMain(m *testing.M) {
	existedBefore := fileutil.Exists(paths.ProjectDataDir)
	status := m.Run()
	if status == 0 {
		if err := detectNestedProjectDataDirLeak(existedBefore, fileutil.Exists(paths.ProjectDataDir)); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error("nested project data dir leak detected", err).Log()
			os.Exit(1)
		}
	}
	os.Exit(status)
}

func detectNestedProjectDataDirLeak(hadBefore, existsAfter bool) error {
	if !hadBefore && existsAfter {
		return fmt.Errorf(ideAdapterNestedDataDirLeakMsg, paths.ProjectDataDir)
	}
	return nil
}

func TestDetectNestedProjectDataDirLeak_FailClosed(t *testing.T) {
	t.Parallel()

	if err := detectNestedProjectDataDirLeak(false, true); err == nil {
		t.Fatal("expected fail-closed error when nested data dir is created during tests")
	} else if !strings.Contains(err.Error(), paths.ProjectDataDir) || !strings.Contains(err.Error(), "SetCliInitializationContext") {
		t.Fatalf("expected actionable error referencing %s and SetCliInitializationContext, got: %v", paths.ProjectDataDir, err)
	}

	if err := detectNestedProjectDataDirLeak(false, false); err != nil {
		t.Fatalf("expected nil when no nested data dir exists, got: %v", err)
	}
	if err := detectNestedProjectDataDirLeak(true, true); err != nil {
		t.Fatalf("expected nil when nested data dir pre-existed before TestMain, got: %v", err)
	}
	if err := detectNestedProjectDataDirLeak(true, false); err != nil {
		t.Fatalf("expected nil when pre-existing nested data dir was removed, got: %v", err)
	}
}

func TestStartLoopbackAuthServer_IsolatesProjectRoot(t *testing.T) {
	cwd, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("resolve package cwd: %v", err)
	}

	srv := newLoopbackAuthServer(t, randomLoopbackTestToken(t))
	serveLoopbackAuthServer(t, srv)
	root := srv.GetProjectRoot()
	if root == "" {
		t.Fatal("expected startLoopbackAuthServer to bind a non-empty temp ProjectRoot")
	}
	if root == cwd || strings.HasPrefix(root, cwd+string(filepath.Separator)) {
		t.Fatalf("expected isolated temp ProjectRoot outside package cwd %q, got %q", cwd, root)
	}
	if fileutil.Exists(paths.ProjectDataDir) {
		t.Fatalf("startLoopbackAuthServer leaked nested %s directory into package cwd %q", paths.ProjectDataDir, cwd)
	}
}
