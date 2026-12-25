package trait_builders

import (
	"fmt"
	"slices"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

// TraitBuilder is an interface for builders that generate trait definitions at a specific version
type TraitBuilder interface {
	// Build returns the trait at this builder's version
	Build() *objects.TraitDefinition
	// GetVersion returns the version this builder generates
	GetVersion() string
	// GetName returns the trait name this builder generates
	GetName() string
}

// VersionedTraitBuilderRegistry manages versioned trait builders
type VersionedTraitBuilderRegistry struct {
	mu       sync.RWMutex
	builders map[string]map[string]TraitBuilder // name -> version -> builder
}

// NewVersionedTraitBuilderRegistry creates a new registry
func NewVersionedTraitBuilderRegistry() *VersionedTraitBuilderRegistry {
	return &VersionedTraitBuilderRegistry{
		builders: make(map[string]map[string]TraitBuilder),
	}
}

// Register registers a builder for a specific trait name and version
func (r *VersionedTraitBuilderRegistry) Register(builder TraitBuilder) {
	if r == nil || builder == nil {
		return
	}
	name := builder.GetName()
	version := builder.GetVersion()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.builders == nil {
		r.builders = make(map[string]map[string]TraitBuilder)
	}
	if r.builders[name] == nil {
		r.builders[name] = make(map[string]TraitBuilder)
	}
	r.builders[name][version] = builder
}

// GetBuilder returns the builder for a specific trait name and version
func (r *VersionedTraitBuilderRegistry) GetBuilder(name, version string) (TraitBuilder, error) {
	if r == nil {
		return nil, errfmt.Errorf("trait builder registry is nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.builders[name] == nil {
		return nil, errfmt.Errorf("no builders found for trait: %s", name)
	}
	builder, ok := r.builders[name][version]
	if !ok {
		return nil, errfmt.Errorf("no builder found for trait %s at version %s", name, version)
	}
	return builder, nil
}

// GetLatestVersion returns the latest version for a trait name
func (r *VersionedTraitBuilderRegistry) GetLatestVersion(name string) (string, error) {
	if r == nil {
		return "", errfmt.Errorf("trait builder registry is nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.builders[name]) == 0 {
		return "", errfmt.Errorf("no builders found for trait: %s", name)
	}

	// Find highest semantic version
	latestVersion := ""
	var maxMajor, maxMinor, maxPatch = -1, -1, -1

	versions := sortedMapKeys(r.builders[name])

	for _, version := range versions {
		// Parse semantic version (format "v1_0_0" -> major=1, minor=0, patch=0)
		var major, minor, patch int
		if _, err := fmt.Sscanf(version, "v%d_%d_%d", &major, &minor, &patch); err == nil {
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
		// Fallback: deterministically return the lexicographically highest version
		return versions[len(versions)-1], nil
	}

	return latestVersion, nil
}

func (r *VersionedTraitBuilderRegistry) readStrings(fn func() []string) []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return fn()
}

// GetAllNames returns all trait names with builders
func (r *VersionedTraitBuilderRegistry) GetAllNames() []string {
	return r.readStrings(func() []string {
		return sortedMapKeys(r.builders)
	})
}

// GetVersions returns all versions for a trait name
func (r *VersionedTraitBuilderRegistry) GetVersions(name string) []string {
	return r.readStrings(func() []string {
		if r.builders[name] == nil {
			return nil
		}
		return sortedMapKeys(r.builders[name])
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
