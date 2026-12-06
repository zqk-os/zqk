package generators

import (
	"path/filepath"
	"testing"

	mcptesting "github.com/zqk-os/zqk/pkg/mcp/testing"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestScenarioGenerator_ErrorPathsAndConvenienceHelper(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// 1. GenerateFromFile missing file -> read error.
	sg := NewScenarioGenerator(filepath.Join(tmpDir, "out-missing"))
	if err := sg.GenerateFromFile(filepath.Join(tmpDir, "does-not-exist.yaml")); err == nil {
		t.Error("expected error when spec file does not exist")
	}

	// 2. GenerateFromFile invalid YAML -> parse error.
	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteStandardFile(badYAML, []byte(":::invalid: [yaml\n")); err != nil {
		t.Fatalf("WriteStandardFile badYAML: %v", err)
	}
	if err := sg.GenerateFromFile(badYAML); err == nil {
		t.Error("expected error for invalid YAML spec file")
	}

	// 3. generateAndWrite MkdirAll failure when outputDir is a regular file.
	blocker := filepath.Join(tmpDir, "blocker-file")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("WriteStandardFile blocker: %v", err)
	}
	sgBlocked := NewScenarioGenerator(blocker)
	if err := sgBlocked.GenerateFromSpecs([]mcptesting.ScenarioSpec{{Name: "demo"}}); err == nil {
		t.Error("expected MkdirAll error when outputDir is a regular file")
	}

	// 4. generateAndWrite WriteToFile failure when target scenario filename is an existing directory.
	writeErrDir := filepath.Join(tmpDir, "write-err-out")
	if err := fileutil.EnsureDir(filepath.Join(writeErrDir, "demo.yaml")); err != nil {
		t.Fatalf("EnsureDir demo.yaml dir: %v", err)
	}
	sgWriteErr := NewScenarioGenerator(writeErrDir)
	if err := sgWriteErr.GenerateFromSpecs([]mcptesting.ScenarioSpec{{Name: "demo"}}); err == nil {
		t.Error("expected WriteToFile error when target scenario path is a directory")
	}

	// 5. GenerateScenariosFromSpecFile end-to-end happy path.
	validSpec := filepath.Join(tmpDir, "valid.yaml")
	specYAML := "scenarios:\n  - name: smoke-scenario\n    description: smoke\n"
	if err := fileutil.WriteStandardFile(validSpec, []byte(specYAML)); err != nil {
		t.Fatalf("WriteStandardFile validSpec: %v", err)
	}
	okOut := filepath.Join(tmpDir, "ok-out")
	if err := GenerateScenariosFromSpecFile(validSpec, okOut); err != nil {
		t.Fatalf("GenerateScenariosFromSpecFile: %v", err)
	}
	entries, err := fileutil.ReadDir(okOut)
	if err != nil || len(entries) != 1 {
		t.Errorf("expected 1 generated scenario file in %s, got len=%d err=%v", okOut, len(entries), err)
	}
}
