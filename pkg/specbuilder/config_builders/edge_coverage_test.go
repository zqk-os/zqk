package config_builders

import (
	"errors"
	"testing"
)

type edgeStubConfigBuilder struct {
	fileName string
	version  string
	data     []byte
	err      error
}

func (s *edgeStubConfigBuilder) GetFileName() string        { return s.fileName }
func (s *edgeStubConfigBuilder) GetVersion() string         { return s.version }
func (s *edgeStubConfigBuilder) Build() ([]byte, error)     { return s.data, s.err }
func (s *edgeStubConfigBuilder) BuildToMap() map[string]any { return map[string]any{} }

func TestRegisterBuilderAndGeneratorErrorPaths(t *testing.T) {
	// Exercise package-level RegisterBuilder (global registry).
	b := &edgeStubConfigBuilder{
		fileName: "edge_cov_test_cfg",
		version:  "1.0.0",
		data:     []byte("ok: true\n"),
	}
	RegisterBuilder(b)
	got, err := GetGlobalRegistry().GetBuilder("edge_cov_test_cfg", "1.0.0")
	if err != nil || got == nil {
		t.Fatalf("expected registered builder in global registry, got %v err=%v", got, err)
	}

	// Exercise GenerateConfig and GenerateLatestConfig error branches on an isolated registry.
	reg := NewVersionedConfigBuilderRegistry()
	reg.Register(&edgeStubConfigBuilder{
		fileName: "failing_cfg",
		version:  "1.0.0",
		err:      errors.New("build boom"),
	})
	gen := &ConfigGenerator{
		registry:  reg,
		outputDir: t.TempDir(),
	}

	if err := gen.GenerateConfig("missing_cfg", "1.0.0"); err == nil {
		t.Fatal("expected error for missing builder")
	}
	if err := gen.GenerateConfig("failing_cfg", "1.0.0"); err == nil {
		t.Fatal("expected error when builder.Build fails")
	}
	if err := gen.GenerateLatestConfig("missing_cfg"); err == nil {
		t.Fatal("expected error for missing latest version")
	}
}
