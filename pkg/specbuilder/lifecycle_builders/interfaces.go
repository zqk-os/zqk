package lifecycle_builders

import (
	"fmt"
	"slices"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

// LifecycleBuilder is an interface for builders that generate lifecycle definitions at a specific version
type LifecycleBuilder interface {
	// Build returns the lifecycle at this builder's version
	Build() *objects.Lifecycle
	// GetVersion returns the version this builder generates
	GetVersion() string
	// GetObjectType returns the object type this builder generates a lifecycle for
	GetObjectType() string
}

// VersionedLifecycleBuilderRegistry manages versioned lifecycle builders
type VersionedLifecycleBuilderRegistry struct {
	mu       sync.RWMutex
	builders map[string]map[string]LifecycleBuilder // objectType -> version -> builder
}

// NewVersionedLifecycleBuilderRegistry creates a new registry
func NewVersionedLifecycleBuilderRegistry() *VersionedLifecycleBuilderRegistry {
	return &VersionedLifecycleBuilderRegistry{
		builders: make(map[string]map[string]LifecycleBuilder),
	}
}

// Register registers a builder for a specific object type and version
func (r *VersionedLifecycleBuilderRegistry) Register(builder LifecycleBuilder) {
	if r == nil || builder == nil {
		return
	}
	objectType := builder.GetObjectType()
	version := builder.GetVersion()
	if objectType == emptyValue || version == emptyValue {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.builders == nil {
		r.builders = make(map[string]map[string]LifecycleBuilder)
	}
	if r.builders[objectType] == nil {
		r.builders[objectType] = make(map[string]LifecycleBuilder)
	}
	r.builders[objectType][version] = builder
}

// GetBuilder returns the builder for a specific object type and version
func (r *VersionedLifecycleBuilderRegistry) GetBuilder(objectType, version string) (LifecycleBuilder, error) {
	if r == nil {
		return nil, errfmt.Errorf("no builders found for object type: %s", objectType)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.builders[objectType] == nil {
		return nil, errfmt.Errorf("no builders found for object type: %s", objectType)
	}
	builder, ok := r.builders[objectType][version]
	if !ok {
		return nil, errfmt.Errorf("no builder found for object type %s at version %s", objectType, version)
	}
	return builder, nil
}

// GetLatestVersion returns the latest version for an object type
// Versions are expected to be in semantic format: "v1_0_0", "v1_1_0", "v2_0_0", etc.
func (r *VersionedLifecycleBuilderRegistry) GetLatestVersion(objectType string) (string, error) {
	if r == nil {
		return "", errfmt.Errorf("no builders found for object type: %s", objectType)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	byVersion := r.builders[objectType]
	if len(byVersion) == 0 {
		return "", errfmt.Errorf("no builders found for object type: %s", objectType)
	}

	versions := sortedMapKeys(byVersion)

	// Find highest semantic version
	latestVersion := ""
	var maxMajor, maxMinor, maxPatch = -1, -1, -1

	for _, version := range versions {
		// Parse semantic version (format "v1_0_0" -> major=1, minor=0, patch=0)
		var major, minor, patch int
		if n, err := fmt.Sscanf(version, "v%d_%d_%d", &major, &minor, &patch); err == nil && n == 3 {
			// Compare semantic versions (major.minor.patch)
			if major > maxMajor ||
				(major == maxMajor && minor > maxMinor) ||
				(major == maxMajor && minor == maxMinor && patch > maxPatch) {
				maxMajor = major
				maxMinor = minor
				maxPatch = patch
				latestVersion = version
			}
		}
	}

	if latestVersion == emptyValue {
		// Deterministic fallback when version strings are non-semver.
		return versions[len(versions)-1], nil
	}

	return latestVersion, nil
}

func (r *VersionedLifecycleBuilderRegistry) readStrings(fn func() []string) []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return fn()
}

// GetAllObjectTypes returns all object types with builders in deterministic sorted order
func (r *VersionedLifecycleBuilderRegistry) GetAllObjectTypes() []string {
	return r.readStrings(func() []string {
		return sortedMapKeys(r.builders)
	})
}

// GetVersions returns all versions for an object type in deterministic sorted order
func (r *VersionedLifecycleBuilderRegistry) GetVersions(objectType string) []string {
	return r.readStrings(func() []string {
		if r.builders[objectType] == nil {
			return nil
		}
		return sortedMapKeys(r.builders[objectType])
	})
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
