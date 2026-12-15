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

	errMsgLoadRuleSetEmptyPath = "notify: load ruleset: empty path"
	errFmtLoadRuleSetRead      = "notify: load ruleset %q: %w"
	errFmtDecodeYAMLRuleSet    = "notify: decode yaml ruleset %q: %w"
	errFmtDecodeJSONRuleSet    = "notify: decode json ruleset %q: %w"
	errFmtInvalidRuleSet       = "notify: invalid ruleset %q: %w"
	errMsgSaveRuleSetEmptyPath = "notify: save ruleset: empty path"
	errFmtSaveRuleSetValidate  = "notify: save ruleset: %w"
	errFmtEncodeYAMLRuleSet    = "notify: encode yaml ruleset: %w"
	errFmtEncodeJSONRuleSet    = "notify: encode json ruleset: %w"
	errFmtWriteRuleSet         = "notify: write ruleset %q: %w"
)

// LoadRuleSet reads, parses, and validates a RuleSet from path (JSON or YAML).
// Fails closed on unreadable files, parse errors, or invalid rules.
func LoadRuleSet(path string) (*RuleSet, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, errfmt.Errorf(errMsgLoadRuleSetEmptyPath)
	}
	raw, err := fileutil.ReadFile(cleaned)
	if err != nil {
		return nil, errfmt.Errorf(errFmtLoadRuleSetRead, cleaned, err)
	}
	var rs RuleSet
	if isYAMLPath(cleaned) {
		if err := yaml.Unmarshal(raw, &rs); err != nil {
			return nil, errfmt.Errorf(errFmtDecodeYAMLRuleSet, cleaned, err)
		}
	} else {
		if err := json.Unmarshal(raw, &rs); err != nil {
			return nil, errfmt.Errorf(errFmtDecodeJSONRuleSet, cleaned, err)
		}
	}
	if err := rs.Validate(); err != nil {
		return nil, errfmt.Errorf(errFmtInvalidRuleSet, cleaned, err)
	}
	return &rs, nil
}

// SaveRuleSet validates and atomically persists rs to path (JSON or YAML)
// using fileutil.WriteDurableSecureFile (POL-CODE-006).
func SaveRuleSet(path string, rs *RuleSet) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return errfmt.Errorf(errMsgSaveRuleSetEmptyPath)
	}
	if err := rs.Validate(); err != nil {
		return errfmt.Errorf(errFmtSaveRuleSetValidate, err)
	}
	var (
		data []byte
		err  error
	)
	if isYAMLPath(cleaned) {
		data, err = yaml.Marshal(rs)
		if err != nil {
			return errfmt.Errorf(errFmtEncodeYAMLRuleSet, err)
		}
	} else {
		data, err = json.MarshalIndent(rs, jsonIndentPrefix, jsonIndentSpaces)
		if err != nil {
			return errfmt.Errorf(errFmtEncodeJSONRuleSet, err)
		}
		data = append(data, '\n')
	}
	if err := fileutil.WriteDurableSecureFile(cleaned, data); err != nil {
		return errfmt.Errorf(errFmtWriteRuleSet, cleaned, err)
	}
	return nil
}

func isYAMLPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == extYAML || ext == extYML
}
