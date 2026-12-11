package configsync

import (
	"fmt"
	"path/filepath"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// readConfigOrMissing reads relPath under projectRoot. When the file is absent:
// if requireFile is true, it returns a FindingMissing error; otherwise nil, nil, nil.
func readConfigOrMissing(projectRoot, relPath, validatorName, label string, requireFile bool) ([]byte, []Finding, error) {
	fullPath := filepath.Join(projectRoot, filepath.FromSlash(relPath))
	data, err := fileutil.ReadFile(fullPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			if requireFile {
				return nil, []Finding{{
					Validator: validatorName,
					Kind:      FindingMissing,
					File:      relPath,
					Entry:     relPath,
					Message:   fmt.Sprintf("required %s %s is missing", label, relPath),
					Severity:  SeverityError,
				}}, nil
			}
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read %s: %w", relPath, err)
	}
	return data, nil, nil
}

// parseYAMLRootNode unmarshals YAML bytes and returns the top-level document node, or nil if empty.
func parseYAMLRootNode(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return doc.Content[0], nil
}

// findYAMLMappingValue returns the value node for key inside a YAML mapping node.
func findYAMLMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
