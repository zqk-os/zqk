package config_builders

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingConfigBuilder struct {
	fileName string
	version  string
}

func (b *failingConfigBuilder) GetFileName() string     { return b.fileName }
func (b *failingConfigBuilder) GetVersion() string      { return b.version }
func (b *failingConfigBuilder) GetData() map[string]any { return nil }
func (b *failingConfigBuilder) Build() ([]byte, error)  { return nil, errors.New("build boom") }

func TestConfigBuildersErrorAndRegistryEdges(t *testing.T) {
	// 1. RegisterBuilder (global registry helper) with a unique test name.
	regName := "edge_cov_global_test_cfg"
	b := NewBaseConfigBuilder(regName, "1.0.0")
	RegisterBuilder(b)
	got, err := GetGlobalRegistry().GetBuilder(regName, "1.0.0")
	if err != nil || got.GetFileName() != regName {
		t.Fatalf("GetBuilder(%q) = (%v, %v)", regName, got, err)
	}

	// 2. ConfigGenerator error paths with an isolated registry.
	reg := NewVersionedConfigBuilderRegistry()
	reg.Register(&failingConfigBuilder{fileName: "broken", version: "1.0.0"})
	reg.Register(NewBaseConfigBuilder("good", "1.0.0"))

	root := t.TempDir()
	cg := &ConfigGenerator{registry: reg, outputDir: root}

	if err := cg.GenerateConfig("broken", "1.0.0"); err == nil {
		t.Fatal("GenerateConfig(failing builder) expected error, got nil")
	}
	if err := cg.GenerateLatestConfig("does_not_exist"); err == nil {
		t.Fatal("GenerateLatestConfig(missing) expected error, got nil")
	}

	// WriteFile failure: pre-create a directory at good.yaml.
	if err := fileutil.MkdirAll(filepath.Join(root, "good.yaml"), paths.DirPerm750); err != nil {
		t.Fatal(err)
	}
	if err := cg.GenerateConfig("good", "1.0.0"); err == nil {
		t.Fatal("GenerateConfig(write to dir) expected error, got nil")
	}

	// GenerateAllConfigs: EnsureOutputDir failure (regular file as outputDir).
	blocker := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	cgBadDir := &ConfigGenerator{registry: reg, outputDir: filepath.Join(blocker, "sub")}
	if err := cgBadDir.GenerateAllConfigs(); err == nil {
		t.Fatal("GenerateAllConfigs(bad dir) expected error, got nil")
	}

	// GenerateAllConfigs: builder failure propagates from errgroup.
	cgFail := &ConfigGenerator{registry: reg, outputDir: filepath.Join(root, "out2")}
	if err := cgFail.GenerateAllConfigs(); err == nil {
		t.Fatal("GenerateAllConfigs(failing builder) expected error, got nil")
	}

	// 3. GenerateBuilderFromYAML error paths: missing input, invalid YAML, unwritable output.
	if err := GenerateBuilderFromYAML(filepath.Join(root, "missing.yaml"), filepath.Join(root, "out.go")); err == nil {
		t.Fatal("GenerateBuilderFromYAML(missing) expected error, got nil")
	}
	badYAML := filepath.Join(root, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":\n\t[invalid"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := GenerateBuilderFromYAML(badYAML, filepath.Join(root, "out.go")); err == nil {
		t.Fatal("GenerateBuilderFromYAML(bad yaml) expected error, got nil")
	}
	goodYAML := filepath.Join(root, "good_src.yaml")
	if err := fileutil.WriteFile(goodYAML, []byte("alpha: 1\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	if err := GenerateBuilderFromYAML(goodYAML, filepath.Join(blocker, "out.go")); err == nil {
		t.Fatal("GenerateBuilderFromYAML(bad output dir) expected error, got nil")
	}
}
