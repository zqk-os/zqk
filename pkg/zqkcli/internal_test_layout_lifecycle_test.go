package internal

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testenvroot"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCopySpecsToInternalTestRootCopiesNestedLifecycles(t *testing.T) {
	testRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), testRoot)
	if _, err := testenvroot.Setup(testRoot); err != nil {
		t.Fatalf("testenvroot.Setup: %v", err)
	}
	if err := copySpecsToInternalTestRoot(testRoot); err != nil {
		t.Fatalf("copySpecsToInternalTestRoot: %v", err)
	}

	nestedBase := filepath.Join(testRoot, paths.ProcessInternalLifecyclesDir, "kernel", "base_object_lifecycle.yaml")
	if _, err := fileutil.Stat(nestedBase); err != nil {
		t.Fatalf("nested base lifecycle was not copied to %s: %v", nestedBase, err)
	}

	packLifecycle := filepath.Join(testRoot, paths.ProcessInternalLifecyclesDir, "backlog_item_lifecycle.yaml")
	if _, err := fileutil.Stat(packLifecycle); err != nil {
		t.Fatalf("pack lifecycle was not copied to %s: %v", packLifecycle, err)
	}

	nestedSpec := filepath.Join(testRoot, paths.ProcessInternalObjectSpecsDir, "kernel", "base_object.yaml")
	if _, err := fileutil.Stat(nestedSpec); err != nil {
		t.Fatalf("nested object spec was not copied to %s: %v", nestedSpec, err)
	}

	loader := objects.NewLifecycleLoader(filepath.Join(testRoot, paths.ProcessInternalLifecyclesDir))
	if _, err := loader.LoadLifecycle("backlog_item"); err != nil {
		t.Fatalf("LoadLifecycle(backlog_item) from copied test root: %v", err)
	}
}
