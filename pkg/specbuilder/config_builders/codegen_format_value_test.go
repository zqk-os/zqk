package config_builders

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFormatValue_systemAccountUsesConstant(t *testing.T) {
	got := formatValue(objects.DefaultSystemAccountID, 1, defaultVersionPackage, "paths_config")
	if got != "objects.DefaultSystemAccountID" {
		t.Fatalf("formatValue(system account) = %q, want objects.DefaultSystemAccountID", got)
	}
}

func TestFormatValue_otherStringStaysQuoted(t *testing.T) {
	got := formatValue("paths_config", 1, defaultVersionPackage, "paths_config")
	if got != `"paths_config"` {
		t.Fatalf("formatValue(other) = %q, want quoted literal", got)
	}
}

func TestGenerateBuilderCode_ExtractsLargeConfigToPackageVar(t *testing.T) {
	cfg := make(map[string]any, 90)
	for i := 0; i < 90; i++ {
		cfg[fmt.Sprintf("key_%03d", i)] = "value"
	}
	code, err := generateBuilderCode(cfg, "large_sample_config", defaultVersion, defaultVersionPackage, "spec/large_sample_config.yaml")
	if err != nil {
		t.Fatalf("generateBuilderCode failed: %v", err)
	}
	if !strings.Contains(code, "var largeSampleConfigData = map[string]any{") {
		t.Fatalf("expected large config to extract package-level var, got:\n%s", code[:min(len(code), 400)])
	}
	if !strings.Contains(code, "builder.SetConfig(largeSampleConfigData)") {
		t.Fatalf("expected constructor to pass extracted package-level var")
	}
}
