package registry

import (
	"encoding/json"

	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// LoadRegistry reads the registry from a file and returns a FieldRegistry.
func LoadRegistry(path string) (*FieldRegistry, error) {
	if err := strutil.ErrorOnBlank(path, "registry path is required"); err != nil {
		return nil, err
	}
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var registry FieldRegistry
	if err := json.Unmarshal(data, &registry); err != nil {
		return nil, err
	}
	if registry.Fields == nil {
		registry.Fields = make(map[string]FieldMetadata)
	}
	return &registry, nil
}
