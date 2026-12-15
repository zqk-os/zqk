package notify

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	extYAML = ".yaml"
	extYML  = ".yml"

	jsonIndentPrefix = ""
	jsonIndentSpaces = "  "
)

// LoadRuleSet reads, parses, and validates a RuleSet from path (JSON or YAML).
// Fails closed on unreadable files, parse errors, or invalid rules.
func LoadRuleSet(path string) (*RuleSet, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, errfmt.Errorf("notify: load ruleset: empty path")
	}
	raw, err := fileutil.ReadFile(cleaned)
	if err != nil {
		return nil, errfmt.Errorf("notify: load ruleset %q: %w", cleaned, err)
	}
	var rs RuleSet
	if isYAMLPath(cleaned) {
		if err := yaml.Unmarshal(raw, &rs); err != nil {
			return nil, errfmt.Errorf("notify: decode yaml ruleset %q: %w", cleaned, err)
		}
	} else {
		if err := json.Unmarshal(raw, &rs); err != nil {
			return nil, errfmt.Errorf("notify: decode json ruleset %q: %w", cleaned, err)
		}
	}
	if err := rs.Validate(); err != nil {
		return nil, errfmt.Errorf("notify: invalid ruleset %q: %w", cleaned, err)
	}
	return &rs, nil
}

// SaveRuleSet validates and atomically persists rs to path (JSON or YAML)
// using fileutil.WriteDurableSecureFile (POL-CODE-006).
func SaveRuleSet(path string, rs *RuleSet) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errfmt.Errorf("notify: save ruleset: empty path")
	}
	if err := rs.Validate(); err != nil {
		return errfmt.Errorf("notify: save ruleset: %w", err)
	}
	var (
		data []byte
		err  error
	)
	if isYAMLPath(cleaned) {
		data, err = yaml.Marshal(rs)
		if err != nil {
			return errfmt.Errorf("notify: encode yaml ruleset: %w", err)
		}
	} else {
		data, err = json.MarshalIndent(rs, jsonIndentPrefix, jsonIndentSpaces)
		if err != nil {
			return errfmt.Errorf("notify: encode json ruleset: %w", err)
		}
		data = append(data, '\n')
	}
	if err := fileutil.WriteDurableSecureFile(cleaned, data); err != nil {
		return errfmt.Errorf("notify: write ruleset %q: %w", cleaned, err)
	}
	return nil
}

func isYAMLPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == extYAML || ext == extYML
}
