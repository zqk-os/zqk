package configsync

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ProviderPresetsValidator validates open-weight provider presets against the
// LLM engine registry and any provider references in config/zqk.yaml.
type ProviderPresetsValidator struct{}

// NewProviderPresetsValidator constructs a ProviderPresetsValidator.
func NewProviderPresetsValidator() *ProviderPresetsValidator {
	return &ProviderPresetsValidator{}
}

func (v *ProviderPresetsValidator) Name() string {
	return "provider_presets"
}

func (v *ProviderPresetsValidator) ConfigSource() string {
	return "pkg/llm.OpenWeightPresets + config/zqk.yaml"
}

func (v *ProviderPresetsValidator) TruthSource() string {
	return "pkg/llm.EngineRegistry"
}

// Validate checks preset uniqueness, completeness, and config provider references.
func (v *ProviderPresetsValidator) Validate(ctx context.Context, projectRoot string) ([]Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	presets := llm.OpenWeightPresets()
	var findings []Finding

	knownProviders := map[string]bool{
		string(llm.EngineOllama):      true,
		string(llm.EngineVLLM):        true,
		string(llm.EngineLlamaServer): true,
		string(llm.EngineCustomLocal): true,
		"openai":                      true,
		"anthropic":                   true,
		"gemini":                      true,
		"xai":                         true,
		"grok":                        true,
	}

	seen := make(map[llm.ProviderEngineType]bool, len(presets))
	reg := llm.NewEngineRegistry()

	for _, p := range presets {
		if seen[p.EngineType] {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingShadowed,
				File:      "pkg/llm/openweight_presets.go",
				Entry:     string(p.EngineType),
				Message:   fmt.Sprintf("duplicate open-weight provider preset %q", p.EngineType),
				Severity:  SeverityError,
			})
			continue
		}
		seen[p.EngineType] = true
		knownProviders[strings.ToLower(string(p.EngineType))] = true

		if strings.TrimSpace(p.DisplayName) == "" || strings.TrimSpace(p.BaseURL) == "" || strings.TrimSpace(p.DefaultModel) == "" {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingMissing,
				File:      "pkg/llm/openweight_presets.go",
				Entry:     string(p.EngineType),
				Message:   fmt.Sprintf("provider preset %q is missing required display_name, base_url, or default_model", p.EngineType),
				Severity:  SeverityError,
			})
			continue
		}

		if err := reg.Register(p.ToEndpointProfile()); err != nil {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingOrphan,
				File:      "pkg/llm/openweight_presets.go",
				Entry:     string(p.EngineType),
				Message:   fmt.Sprintf("provider preset %q failed EngineRegistry registration: %v", p.EngineType, err),
				Severity:  SeverityError,
			})
		}
	}

	// Cross-check any llm.provider / llm.engine reference declared in config/zqk.yaml.
	relCfg := filepath.ToSlash(filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName))
	cfgPath := filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	data, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return findings, nil
		}
		return nil, fmt.Errorf("read %s: %w", relCfg, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 {
		logging.LogSwallowedError(err)
		return findings, nil
	}
	llmNode := findYAMLMappingValue(doc.Content[0], "llm")
	for _, key := range []string{"provider", "engine"} {
		valNode := findYAMLMappingValue(llmNode, key)
		if valNode == nil || valNode.Kind != yaml.ScalarNode {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(valNode.Value))
		if val != "" && !knownProviders[val] {
			findings = append(findings, Finding{
				Validator: v.Name(),
				Kind:      FindingOrphan,
				File:      relCfg,
				Line:      valNode.Line,
				Entry:     valNode.Value,
				Message:   fmt.Sprintf("llm.%s %q does not match any registered provider preset or engine", key, valNode.Value),
				Severity:  SeverityError,
			})
		}
	}

	return findings, nil
}
