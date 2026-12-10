package config

import (
	"maps"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ProfileType represents the type of profile
type ProfileType string

const (
	ProfileTypeCLIContext        ProfileType = "cli_context"
	ProfileTypeMetricsSampler    ProfileType = "metrics_sampler"
	ProfileTypeTransceiverRouter ProfileType = "transceiver_router"
)

const (
	profileKindExpected = "profile"
	nullStringValue     = "null"
	yamlFileExtension   = ".yaml"
	hyphenChar          = "-"
	underscoreChar      = "_"

	errCircularInheritanceFmt = "circular inheritance detected: %s"
	errProfileNotFoundFmt     = "profile not found: %s"
	errReadProfileFmt         = "failed to read profile file %s: %w"
	errParseProfileFmt        = "failed to parse profile file %s: %w"
	errInvalidProfileKindFmt  = "invalid profile kind: %s (expected 'profile')"
	errLoadParentProfileFmt   = "failed to load parent profile %s: %w"
	errProfileTypeMismatchFmt = "profile type mismatch: %s extends %s but types differ (%s vs %s)"
	emptyPath                 = ""
)

// UnifiedProfile represents the unified profile schema
type UnifiedProfile struct {
	// Shared Header
	SchemaVersion string          `yaml:"schema_version"`
	Kind          string          `yaml:"kind"` // Should be "profile"
	Type          ProfileType     `yaml:"type"` // "cli_context" or "metrics_sampler"
	Metadata      ProfileMetadata `yaml:"metadata"`

	// Domain-Specific Spec (routed based on Type)
	Spec map[string]any `yaml:"spec"`

	// Resolved values after inheritance (computed)
	ResolvedSpec map[string]any `yaml:"-"`
}

// ProfileMetadata contains profile metadata
type ProfileMetadata struct {
	Name        string `yaml:"name"`
	Extends     string `yaml:"extends,omitempty"`
	Description string `yaml:"description,omitempty"`
}

// ProfileLoader loads and resolves unified profiles with inheritance
type ProfileLoader struct {
	profilesDir string
	cache       stampmemo.Table[*UnifiedProfile] // keyed by profile name (closed profile tree)
}

// NewProfileLoader creates a new unified profile loader
func NewProfileLoader(profilesDir string) *ProfileLoader {
	if profilesDir == emptyPath {
		profilesDir = findProfilesDir()
	}
	return &ProfileLoader{
		profilesDir: profilesDir,
	}
}

// LoadProfileWithInheritance loads a profile and resolves its inheritance chain
func (pl *ProfileLoader) LoadProfileWithInheritance(profileName string) (*UnifiedProfile, error) {
	if pl == nil {
		return nil, errfmt.Errorf("profile loader is nil")
	}
	if !isSafeProfileName(profileName) {
		return nil, errfmt.Errorf("invalid profile name: %q", profileName)
	}
	path := pl.resolveProfilePath(profileName)
	return pl.cache.Load(profileName, stampmemo.Of(path), func() (*UnifiedProfile, error) {
		return pl.loadProfileWithInheritanceRecursive(profileName, make(map[string]bool))
	})
}

// loadProfileWithInheritanceRecursive recursively loads profile and resolves inheritance
func (pl *ProfileLoader) loadProfileWithInheritanceRecursive(profileName string, visited map[string]bool) (*UnifiedProfile, error) {
	if !isSafeProfileName(profileName) {
		return nil, errfmt.Errorf("invalid profile name: %q", profileName)
	}
	// Check for circular inheritance
	if visited[profileName] {
		return nil, errfmt.Errorf(errCircularInheritanceFmt, profileName)
	}
	visited[profileName] = true

	// Resolve profile file path
	profilePath := pl.resolveProfilePath(profileName)
	if profilePath == emptyPath {
		return nil, errfmt.Errorf(errProfileNotFoundFmt, profileName)
	}

	// Load the profile file
	data, err := fileutil.ReadFile(profilePath)
	if err != nil {
		return nil, errfmt.Errorf(errReadProfileFmt, profilePath, err)
	}

	var profile UnifiedProfile
	if err := yaml.Unmarshal(data, &profile); err != nil {
		return nil, errfmt.Errorf(errParseProfileFmt, profilePath, err)
	}

	// Validate profile structure
	if profile.Kind != profileKindExpected {
		return nil, errfmt.Errorf(errInvalidProfileKindFmt, profile.Kind)
	}

	// Initialize resolved spec with current profile's spec
	profile.ResolvedSpec = make(map[string]any)
	if profile.Spec != nil {
		maps.Copy(profile.ResolvedSpec, profile.Spec)
	}

	// If this profile extends another, load and merge parent
	if profile.Metadata.Extends != emptyPath && profile.Metadata.Extends != nullStringValue {
		parentProfile, err := pl.loadProfileWithInheritanceRecursive(profile.Metadata.Extends, visited)
		if err != nil {
			return nil, errfmt.Errorf(errLoadParentProfileFmt, profile.Metadata.Extends, err)
		}

		// Validate that parent has same type
		if parentProfile.Type != profile.Type {
			return nil, errfmt.Errorf(errProfileTypeMismatchFmt,
				profileName, profile.Metadata.Extends, profile.Type, parentProfile.Type)
		}

		// Merge parent's resolved spec (child overrides parent, recursively for nested maps)
		profile.ResolvedSpec = mergeProfileMaps(parentProfile.ResolvedSpec, profile.ResolvedSpec)
	}

	return &profile, nil
}

// mergeProfileMaps recursively merges parent and child maps without aliasing nested maps.
func mergeProfileMaps(parent, child map[string]any) map[string]any {
	merged := make(map[string]any)
	for k, v := range parent {
		if pm, ok := v.(map[string]any); ok {
			merged[k] = mergeProfileMaps(pm, nil)
		} else {
			merged[k] = v
		}
	}
	for k, v := range child {
		if cm, ok := v.(map[string]any); ok {
			if pm, exists := merged[k].(map[string]any); exists {
				merged[k] = mergeProfileMaps(pm, cm)
				continue
			}
			merged[k] = mergeProfileMaps(nil, cm)
			continue
		}
		merged[k] = v
	}
	return merged
}

func isSafeProfileName(profileName string) bool {
	trimmed := strings.TrimSpace(profileName)
	if trimmed == emptyPath || trimmed != profileName {
		return false
	}
	if strings.ContainsAny(profileName, "/\\\x00") || strings.Contains(profileName, "..") {
		return false
	}
	return true
}

// resolveProfilePath finds the profile file path
func (pl *ProfileLoader) resolveProfilePath(profileName string) string {
	if pl == nil || pl.profilesDir == emptyPath || !isSafeProfileName(profileName) {
		return ""
	}
	// Try different file name formats
	possibleNames := []string{
		profileName + yamlFileExtension,
		strings.ReplaceAll(profileName, hyphenChar, underscoreChar) + yamlFileExtension,
		strings.ReplaceAll(profileName, underscoreChar, hyphenChar) + yamlFileExtension,
	}

	for _, name := range possibleNames {
		profilePath, err := safepath.JoinUnderRoot(pl.profilesDir, name)
		if err != nil {
			continue
		}
		if info, err := fileutil.Stat(profilePath); err == nil && !info.IsDir() {
			return profilePath
		}
	}

	return ""
}

// findProfilesDir attempts to find the profile specs directory
func findProfilesDir() string {
	return paths.FirstExistingFromCwd(paths.ProcessInternalProfileSpecsDir)
}

func (pl *ProfileLoader) ClearCache() {
	if pl == nil {
		return
	}
	pl.cache.Reset()
}
