package docman

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func TestDocmanRegister_StructuredJSONAndYAMLOutput(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SkipSetupTestEnvironment: false,
		SkipFileStorage:          false,
	})
	tmpDir := proj.Root

	docPath := filepath.Join(tmpDir, "docs", "releases", "v0.11.9.md")
	if err := fileutil.MkdirAll(filepath.Dir(docPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := fileutil.WriteFile(docPath, []byte("# ZQK v0.11.9\nRelease highlights.\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}

	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	origDir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd failed: %v", err)
	}
	defer func() {
		if err := fileutil.Chdir(origDir); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	}()
	if err := fileutil.Chdir(tmpDir); err != nil {
		t.Fatalf("chdir failed: %v", err)
	}

	outDir := filepath.Join(tmpDir, "out")
	if err := fileutil.MkdirAll(outDir, 0o750); err != nil {
		t.Fatalf("mkdir outDir: %v", err)
	}

	// 1. Dry-run JSON output
	dryJSONPath := filepath.Join(outDir, "dry.json")
	cmd := NewRegisterCmd()
	cmd.SetArgs([]string{"--path", "docs/releases/v0.11.9.md", "--dry-run", "-f", "json", "-o", dryJSONPath})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("register --dry-run -f json failed: %v", err)
	}
	rawDry, err := fileutil.ReadFile(dryJSONPath)
	if err != nil {
		t.Fatalf("read dry.json: %v", err)
	}
	var dryRes RegisterResult
	if err := json.Unmarshal(rawDry, &dryRes); err != nil {
		t.Fatalf("json.Unmarshal dry-run output failed: %v\nraw=%s", err, string(rawDry))
	}
	if !dryRes.DryRun || dryRes.Created != 1 || dryRes.Skipped != 0 {
		t.Fatalf("unexpected dry-run json result: %+v", dryRes)
	}

	// 2. Real register JSON output
	regJSONPath := filepath.Join(outDir, "reg.json")
	cmd2 := NewRegisterCmd()
	cmd2.SetArgs([]string{"--path", "docs/releases/v0.11.9.md", "-f", "json", "-o", regJSONPath})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("register -f json failed: %v", err)
	}
	rawReg, err := fileutil.ReadFile(regJSONPath)
	if err != nil {
		t.Fatalf("read reg.json: %v", err)
	}
	var regRes RegisterResult
	if err := json.Unmarshal(rawReg, &regRes); err != nil {
		t.Fatalf("json.Unmarshal register output failed: %v\nraw=%s", err, string(rawReg))
	}
	if regRes.DryRun || regRes.Created != 1 || regRes.Skipped != 0 || len(regRes.Paths) != 1 {
		t.Fatalf("unexpected register json result: %+v", regRes)
	}

	// 3. Re-register YAML output -> skipped=1
	yamlPath := filepath.Join(outDir, "reg.yaml")
	cmd3 := NewRegisterCmd()
	cmd3.SetArgs([]string{"--path", "docs/releases/v0.11.9.md", "-f", "yaml", "-o", yamlPath})
	if err := cmd3.Execute(); err != nil {
		t.Fatalf("register -f yaml failed: %v", err)
	}
	rawYAML, err := fileutil.ReadFile(yamlPath)
	if err != nil {
		t.Fatalf("read reg.yaml: %v", err)
	}
	var yamlRes RegisterResult
	if err := yaml.Unmarshal(rawYAML, &yamlRes); err != nil {
		t.Fatalf("yaml.Unmarshal register output failed: %v\nraw=%s", err, string(rawYAML))
	}
	if yamlRes.Created != 0 || yamlRes.Skipped != 1 {
		t.Fatalf("unexpected register yaml result on second run: %+v", yamlRes)
	}
}

func TestRenderRegisterOutput_UpdateExistingHintsAutoSeal(t *testing.T) {
	var buf bytes.Buffer
	cmd := NewRegisterCmd()
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))

	if err := renderRegisterOutput(cmd, "table", RegisterResult{Updated: 1}, true); err != nil {
		t.Fatalf("renderRegisterOutput failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "content hashes unchanged") || !strings.Contains(out, "docman verify --auto-seal") {
		t.Fatalf("expected --update-existing output to clarify hashes are unchanged and point to docman verify --auto-seal (#2703), got:\n%s", out)
	}
}
