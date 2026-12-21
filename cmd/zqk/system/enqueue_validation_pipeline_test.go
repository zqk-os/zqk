package system

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestRunEnqueueValidationForObjectViaPipeline_EmptyInputs(t *testing.T) {
	// Serial: the empty project root is resolved through the process environment.
	tmpDir := t.TempDir()
	// Validation enqueue writes asynchronously. Drain those writes before the
	// temporary directory is removed.
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	if err := RunEnqueueValidationForObjectViaPipeline("", "OBJ-1", "backlog_item", "file.yaml"); err != nil {
		t.Fatalf("expected nil error for empty projectRoot, got %v", err)
	}
	if err := RunEnqueueValidationForObjectViaPipeline("test-root", "", "backlog_item", "file.yaml"); err != nil {
		t.Fatalf("expected nil error for empty objectID, got %v", err)
	}
}
