package profile_builders

import (
	"fmt"
	"slices"
	"sync"

	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// ProfileBuilder is an interface for builders that generate profile definitions at a specific version
type ProfileBuilder interface {
	// Build returns the profile at this builder's version
	Build() *config.UnifiedProfile
	// GetVersion returns the version this builder generates
	GetVersion() string
	// GetName returns the profile name this builder generates
	GetName() string
}

// VersionedProfileBuilderRegistry manages versioned profile builders
type VersionedProfileBuilderRegistry struct {
	mu       sync.RWMutex
	builders map[string]map[string]ProfileBuilder // name -> version -> builder
}

// NewVersionedProfileBuilderRegistry creates a new registry
func NewVersionedProfileBuilderRegistry() *VersionedProfileBuilderRegistry {
	return &VersionedProfileBuilderRegistry{
		builders: make(map[string]map[string]ProfileBuilder),
	}
}

// Register registers a builder for a specific profile name and version
func (r *VersionedProfileBuilderRegistry) Register(builder ProfileBuilder) {
	if r == nil || builder == nil {
		return
	}
	name := builder.GetName()
	version := builder.GetVersion()
	if name == emptyValue || version == emptyValue {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.builders == nil {
		r.builders = make(map[string]map[string]ProfileBuilder)
	}
	if r.builders[name] == nil {
		r.builders[name] = make(map[string]ProfileBuilder)
	}
	r.builders[name][version] = builder
}

// GetBuilder returns the builder for a specific profile name and version
func (r *VersionedProfileBuilderRegistry) GetBuilder(name, version string) (ProfileBuilder, error) {
	if r == nil {
		return nil, errfmt.Errorf("no builders found for profile: %s", name)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.builders[name] == nil {
		return nil, errfmt.Errorf("no builders found for profile: %s", name)
	}
	builder, ok := r.builders[name][version]
	if !ok {
		return nil, errfmt.Errorf("no builder found for profile %s at version %s", name, version)
	}
	return builder, nil
}

// GetLatestVersion returns the latest version for a profile name
func (r *VersionedProfileBuilderRegistry) GetLatestVersion(name string) (string, error) {
	if r == nil {
		return "", errfmt.Errorf("no builders found for profile: %s", name)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	byVersion := r.builders[name]
	if len(byVersion) == 0 {
		return "", errfmt.Errorf("no builders found for profile: %s", name)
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

func (r *VersionedProfileBuilderRegistry) readStrings(fn func() []string) []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return fn()
}

// GetAllNames returns all profile names with builders in deterministic sorted order
func (r *VersionedProfileBuilderRegistry) GetAllNames() []string {
	return r.readStrings(func() []string {
		return sortedMapKeys(r.builders)
	})
}

// GetVersions returns all versions for a profile name in deterministic sorted order
func (r *VersionedProfileBuilderRegistry) GetVersions(name string) []string {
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
