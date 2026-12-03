package system

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunGlossaryMaintenanceAfterAutofix_CapSkipsWithoutError(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	tmpDir := proj.Root

	specsDir := filepath.Join(tmpDir, autoFixGlossarySpecsDir)
	for _, dir := range []string{
		specsDir,
		filepath.Join(tmpDir, paths.CLICommandSpecsDir),
		filepath.Join(tmpDir, autoFixGlossaryLifeDir),
		filepath.Join(tmpDir, autoFixGlossaryConfigDir),
	} {
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			t.Fatalf("MkdirAll %s: %v", dir, err)
		}
	}

	// Create 12 missing glossary specs so len(missing) exceeds the default cap (10).
	for i := 1; i <= 12; i++ {
		name := fmt.Sprintf("term_%02d.yaml", i)
		body := fmt.Sprintf("ontology: term_%02d\ndescription: Description for term %02d\n", i, i)
		if err := fileutil.WriteFile(filepath.Join(specsDir, name), []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	cmd := &cobra.Command{Use: "auto-fix-batch"}
	if err := runGlossaryMaintenanceAfterAutofix(cmd, tmpDir, proj.FileStorage, true); err != nil {
		t.Fatalf("expected glossary cap to warn and return nil (non-error skip), got error: %v", err)
	}
}
