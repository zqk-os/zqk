package builders

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
)

// SpecBuilder is an interface for builders that generate object specs at a specific version
type SpecBuilder interface {
	// Build returns the spec at this builder's version
	Build() *objects.Spec
	// GetVersion returns the version this builder generates
	GetVersion() string
	// GetOntology returns the ontology/name of the spec this builder generates
	GetOntology() string
}

// VersionedBuilderRegistry manages versioned builders
type VersionedBuilderRegistry struct {
	mu       sync.RWMutex
	builders map[string]map[string]SpecBuilder // ontology -> version -> builder
}

// NewVersionedBuilderRegistry creates a new registry
func NewVersionedBuilderRegistry() *VersionedBuilderRegistry {
	return &VersionedBuilderRegistry{
		builders: make(map[string]map[string]SpecBuilder),
	}
}

// Register registers a builder for a specific ontology and version
func (r *VersionedBuilderRegistry) Register(builder SpecBuilder) {
	if r == nil || builder == nil {
		return
	}
	ontology := strings.TrimSpace(builder.GetOntology())
	version := strings.TrimSpace(builder.GetVersion())
	if ontology == emptyValue || version == emptyValue {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.builders == nil {
		r.builders = make(map[string]map[string]SpecBuilder)
	}
	if r.builders[ontology] == nil {
		r.builders[ontology] = make(map[string]SpecBuilder)
	}
	r.builders[ontology][version] = builder
}

// GetBuilder returns the builder for a specific ontology and version
func (r *VersionedBuilderRegistry) GetBuilder(ontology, version string) (SpecBuilder, error) {
	if r == nil {
		return nil, errfmt.Errorf("builder registry is nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.builders[ontology] == nil {
		return nil, errfmt.Errorf("no builders found for ontology: %s", ontology)
	}

	// Normalize version (e.g., "2.0.0" -> "v2_0_0")
	normalizedVersion := ParseInstanceVersion(version)

	builder, ok := r.builders[ontology][normalizedVersion]
	if !ok {
		// Fallback: try raw version if normalization didn't help (or if it was already normalized)
		builder, ok = r.builders[ontology][version]
		if !ok {
			return nil, errfmt.Errorf("no builder found for ontology %s at version %s (tried %s and %s)",
				ontology, version, normalizedVersion, version)
		}
	}
	return builder, nil
}

// GetLatestVersion returns the latest version for an ontology
// Versions are expected to be in semantic format: "v1_0_0", "v1_1_0", "v2_0_0", etc.
func (r *VersionedBuilderRegistry) GetLatestVersion(ontology string) (string, error) {
	if r == nil {
		return "", errfmt.Errorf("builder registry is nil")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.builders[ontology]) == 0 {
		return "", errfmt.Errorf("no builders found for ontology: %s", ontology)
	}

	// Find highest semantic version
	latestVersion := ""
	var maxMajor, maxMinor, maxPatch = -1, -1, -1

	for version := range r.builders[ontology] {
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
		// Deterministic fallback: return lexicographically highest version if semantic parsing failed.
		fallback := make([]string, 0, len(r.builders[ontology]))
		for version := range r.builders[ontology] {
			fallback = append(fallback, version)
		}
		sort.Strings(fallback)
		return fallback[len(fallback)-1], nil
	}

	return latestVersion, nil
}

// GetAllOntologies returns all ontologies with builders
func (r *VersionedBuilderRegistry) GetAllOntologies() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	ontologies := make([]string, 0, len(r.builders))
	for ontology := range r.builders {
		ontologies = append(ontologies, ontology)
	}
	sort.Strings(ontologies)
	return ontologies
}

// GetVersions returns all versions for an ontology
func (r *VersionedBuilderRegistry) GetVersions(ontology string) []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.builders[ontology] == nil {
		return nil
	}
	versions := make([]string, 0, len(r.builders[ontology]))
	for version := range r.builders[ontology] {
		versions = append(versions, version)
	}
	sort.Strings(versions)
	return versions
}
