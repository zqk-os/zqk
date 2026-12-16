// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package objects

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/strutil"
)

const skillManifestFilename = "SKILL.md"

// ValidateCompanionFilePath validates a relative companion file path inside a skill pack.
// It enforces canonical POSIX slash-separated relative paths and rejects absolute paths,
// drive-letter prefixes, backslashes, NUL bytes, empty/dot/parent segments, and any attempt
// to overwrite SKILL.md.
func ValidateCompanionFilePath(relPath string) (string, error) {
	if err := strutil.ErrorOnBlank(relPath, "companion file path must not be empty"); err != nil {
		return "", err
	}
	if strings.ContainsRune(relPath, '\x00') {
		return "", fmt.Errorf("companion file path %q contains NUL byte", relPath)
	}
	if strings.Contains(relPath, `\`) {
		return "", fmt.Errorf("companion file path %q must use forward slashes", relPath)
	}
	if strings.HasPrefix(relPath, "/") || filepath.IsAbs(relPath) {
		return "", fmt.Errorf("companion file path %q must be relative", relPath)
	}
	if len(relPath) >= 2 && relPath[1] == ':' {
		return "", fmt.Errorf("companion file path %q must not include a drive prefix", relPath)
	}

	segments := strings.Split(relPath, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("companion file path %q contains invalid segment %q", relPath, seg)
		}
	}

	cleaned := path.Clean(relPath)
	if cleaned != relPath || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("companion file path %q is not canonical", relPath)
	}
	if strings.EqualFold(cleaned, skillManifestFilename) {
		return "", fmt.Errorf("companion file path %q cannot overwrite %s", relPath, skillManifestFilename)
	}
	return cleaned, nil
}

// ExtractCompanionFiles extracts and validates the optional companion_files map from
// an agent_skill kernel object. Returns (nil, nil) when companion_files is absent or empty.
func ExtractCompanionFiles(obj map[string]any) (map[string]string, error) {
	if obj == nil {
		return nil, nil
	}
	raw, exists := obj[FieldKeyCompanionFiles]
	if !exists || raw == nil {
		return nil, nil
	}

	switch typed := raw.(type) {
	case map[string]string:
		return validateCompanionStringMap(typed)
	case map[string]any:
		return validateCompanionAnyMap(typed)
	case map[any]any:
		return validateCompanionLegacyMap(typed)
	default:
		return nil, fmt.Errorf("%s must be a map of relative path to UTF-8 content, got %T", FieldKeyCompanionFiles, raw)
	}
}

func validateCompanionStringMap(raw map[string]string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for relPath, content := range raw {
		cleanPath, err := ValidateCompanionFilePath(relPath)
		if err != nil {
			return nil, err
		}
		out[cleanPath] = content
	}
	return out, nil
}

func validateCompanionAnyMap(raw map[string]any) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for relPath, val := range raw {
		cleanPath, err := ValidateCompanionFilePath(relPath)
		if err != nil {
			return nil, err
		}
		content, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%q] must be a string, got %T", FieldKeyCompanionFiles, relPath, val)
		}
		out[cleanPath] = content
	}
	return out, nil
}

func validateCompanionLegacyMap(raw map[any]any) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(raw))
	for k, val := range raw {
		relPath, ok := k.(string)
		if !ok {
			return nil, fmt.Errorf("%s key must be a string, got %T", FieldKeyCompanionFiles, k)
		}
		cleanPath, err := ValidateCompanionFilePath(relPath)
		if err != nil {
			return nil, err
		}
		content, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("%s[%q] must be a string, got %T", FieldKeyCompanionFiles, relPath, val)
		}
		out[cleanPath] = content
	}
	return out, nil
}
