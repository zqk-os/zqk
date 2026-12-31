package validation

import (
	"github.com/zqk-os/zqk/pkg/objects"
)

const emptyValue = ""

// Namespace layer constants - DEPRECATED: Use NamespacesConfig instead
// These are kept for backward compatibility but should not be used in new code
const (
	NamespaceLayerZqk         = "zqk"
	NamespaceLayerDomain      = "domain"
	NamespaceLayerIntegration = "integration"
)

// NamespaceLayerPattern is the regex pattern for namespace ID validation - DEPRECATED
// Use GetNamespaceValidationPattern() from NamespacesConfig instead
var NamespaceLayerPattern = getNamespaceValidationPattern()

// getNamespaceValidationPattern returns the namespace validation pattern from config
// Falls back to spec file pattern, then to default
func getNamespaceValidationPattern() string {
	return namespaceValidationPatternFrom(GetGlobalNamespacesConfig(), objects.GetGlobalSpecLoader())
}

func namespaceValidationPatternFrom(config *NamespacesConfig, specLoader *objects.SpecLoader) string {
	// First try to get from config
	if config != nil {
		pattern := config.GetNamespaceValidationPattern()
		if pattern != emptyValue {
			return pattern
		}
	}

	// Fallback: try to read from spec file
	// This ensures the spec file is the source of truth
	if specLoader != nil {
		spec, err := specLoader.LoadSpecWithInheritance("base_object.yaml")
		if err == nil && spec != nil {
			if fields, ok := spec.Fields[objects.FieldKeyNamespaceID].(map[string]any); ok {
				if validation, ok := fields["validation"].(map[string]any); ok {
					if pattern := objects.GetString(validation, "pattern"); pattern != emptyValue {
						return pattern
					}
				}
			}
		}
	}

	// Ultimate fallback
	return `^(zqk|domain|integration):[a-z0-9_]+(:[a-z0-9_]+)*$`
}

// ValidNamespaceLayers returns valid namespace layers from config - DEPRECATED
// Use NamespacesConfig.GetNamespaceLayers() instead
var ValidNamespaceLayers = getValidNamespaceLayers()

func getValidNamespaceLayers() []string {
	return validNamespaceLayersFrom(GetGlobalNamespacesConfig())
}

func validNamespaceLayersFrom(config *NamespacesConfig) []string {
	if config != nil {
		return config.GetNamespaceLayers()
	}
	return []string{"zqk", "domain", "integration"} // Fallback
}

// Common namespace ID constants - DEPRECATED: Use NamespacesConfig instead
// These are now functions to avoid initialization cycles
var (
	DefaultNamespaceKernel         = getDefaultNamespaceKernel()
	DefaultNamespaceProjectMgmt    = getDefaultNamespaceProjectMgmt()
	DefaultNamespaceKernelCLI      = getDefaultNamespaceKernelCLI()
	DefaultNamespaceKernelMetrics  = getDefaultNamespaceKernelMetrics()
	DefaultNamespaceOrganizational = getDefaultNamespaceOrganizational()
)

func defaultNamespaceLayerRef(config *NamespacesConfig, idx int, suffix, fallback string) string {
	if config != nil {
		layers := config.GetNamespaceLayers()
		if len(layers) > idx {
			return layers[idx] + suffix
		}
	}
	return fallback
}

func getDefaultNamespaceKernel() string {
	return defaultNamespaceLayerRef(GetGlobalNamespacesConfig(), 0, ":kernel", "zqk:kernel")
}

func getDefaultNamespaceProjectMgmt() string {
	return defaultNamespaceLayerRef(GetGlobalNamespacesConfig(), 0, ":project_mgmt", "zqk:project_mgmt")
}

func getDefaultNamespaceKernelCLI() string {
	return getDefaultNamespaceKernel() + ":cli"
}

func getDefaultNamespaceKernelMetrics() string {
	return getDefaultNamespaceKernel() + ":metrics"
}

func getDefaultNamespaceOrganizational() string {
	return defaultNamespaceLayerRef(GetGlobalNamespacesConfig(), 1, ":organizational", "domain:organizational")
}

// System origin constants - DEPRECATED: Use NamespacesConfig instead
var (
	DefaultOriginSystem  = getDefaultOriginSystem()
	DefaultOriginProject = getDefaultOriginProject()
)

func defaultOriginFrom(config *NamespacesConfig, system bool) string {
	if config != nil {
		if system {
			return config.GetSystemOrigin()
		}
		return config.GetProjectOrigin()
	}
	return "zqk" // Fallback
}

func getDefaultOriginSystem() string {
	return defaultOriginFrom(GetGlobalNamespacesConfig(), true)
}

func getDefaultOriginProject() string {
	return defaultOriginFrom(GetGlobalNamespacesConfig(), false)
}
