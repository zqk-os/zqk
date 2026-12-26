package metrics

import (
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// SamplerConfigFile represents the sampler configuration file structure.
// Profile refs resolve from `.zqk/metrics/profiles/` (`paths.MetricsProfilesDir`).
type SamplerConfigFile struct {
	Defaults struct {
		Enabled         bool   `yaml:"enabled"`
		BatchSize       int    `yaml:"batch_size"`
		MaxBatchSize    int    `yaml:"max_batch_size"`
		FlushInterval   string `yaml:"flush_interval"` // Duration string (e.g., "5m")
		GroupByObjectID bool   `yaml:"group_by_object_id"`
	} `yaml:"defaults"`

	// Profile references — names of profiles to load from MetricsProfilesDir
	ProfileRefs []string `yaml:"profile_refs,omitempty"`

	// Inline profiles (alternative to profile_refs, for quick overrides)
	// These follow the unified profile schema but are defined inline
	Profiles map[string]map[string]any `yaml:"profiles,omitempty"`

	// Legacy: Direct sampler configs (deprecated, use profiles instead)
	Samplers []struct {
		ObjectKind      string `yaml:"object_kind"`
		FieldName       string `yaml:"field_name,omitempty"`
		MetricType      string `yaml:"metric_type"`
		Enabled         bool   `yaml:"enabled"`
		BatchSize       int    `yaml:"batch_size"`
		MaxBatchSize    int    `yaml:"max_batch_size"`
		FlushInterval   string `yaml:"flush_interval"`
		GroupByObjectID bool   `yaml:"group_by_object_id"`
		Description     string `yaml:"description,omitempty"`
	} `yaml:"samplers,omitempty"`

	OptOut []string `yaml:"opt_out"` // Object kinds that should never use sampling
	OptIn  []string `yaml:"opt_in"`  // Object kinds that require explicit opt-in
}

var samplerConfigs stampmemo.Table[*SamplerConfigFile] // keyed by config path
var samplerConfigPaths stampmemo.Table[string]         // keyed by projectRoot; stamp is candidate files

// LoadSamplerConfig loads sampler configuration from a YAML file
func LoadSamplerConfig(configPath string) (*SamplerConfigFile, error) {
	return samplerConfigs.Load(configPath, stampmemo.Of(configPath), func() (*SamplerConfigFile, error) {
		return readSamplerConfig(configPath)
	})
}

func readSamplerConfig(configPath string) (*SamplerConfigFile, error) {
	data, err := fileutil.ReadFile(configPath)
	if err != nil {
		return nil, errfmt.Newf("failed to read sampler config").Wrap(err)
	}

	var config SamplerConfigFile
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, errfmt.Newf("failed to parse sampler config").Wrap(err)
	}

	return &config, nil
}

func samplerConfigCandidates(projectRoot string) (legacy, alt string) {
	legacy = filepath.Join(projectRoot, paths.ProcessInternalConfigsDir, "metrics_sampler_config"+paths.YAMLExtension)
	alt = filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir, paths.SamplerConfigFile)
	return legacy, alt
}

// FindSamplerConfigFile finds the sampler configuration file in the project
func FindSamplerConfigFile(projectRoot string) (string, error) {
	legacy, alt := samplerConfigCandidates(projectRoot)
	return samplerConfigPaths.Load(projectRoot, stampmemo.OfAll(legacy, alt), func() (string, error) {
		if hit := stampmemo.FirstExisting([]string{legacy, alt}); hit != "" {
			return hit, nil
		}
		return "", errfmt.Errorf("sampler config file not found")
	})
}

// ApplySamplerConfig applies sampler configuration to a registry
func ApplySamplerConfig(registry *SamplerRegistry, configFile *SamplerConfigFile, _ string) error {
	defaultFlushInterval, err := time.ParseDuration(configFile.Defaults.FlushInterval)
	if err != nil {
		return errfmt.Newf("invalid default flush_interval").Wrap(err)
	}

	profileLoader := NewProfileLoader("")

	if err := applyProfileRefs(registry, profileLoader, configFile, defaultFlushInterval); err != nil {
		return err
	}
	if err := applyInlineProfiles(registry, profileLoader, configFile, defaultFlushInterval); err != nil {
		return err
	}
	return applyLegacySamplerConfigs(registry, configFile, defaultFlushInterval)
}

func applyProfileRefs(registry *SamplerRegistry, profileLoader *ProfileLoader, configFile *SamplerConfigFile, defaultFlushInterval time.Duration) error {
	for _, profileName := range configFile.ProfileRefs {
		samplerProfile, err := profileLoader.LoadProfile(profileName)
		if err != nil {
			return errfmt.Errorf("failed to load metrics profile %s: %w", profileName, err)
		}
		if err := applySamplerProfile(registry, samplerProfile, configFile, defaultFlushInterval); err != nil {
			return errfmt.Errorf("failed to apply profile %s: %w", profileName, err)
		}
	}
	return nil
}

func applyInlineProfiles(registry *SamplerRegistry, profileLoader *ProfileLoader, configFile *SamplerConfigFile, defaultFlushInterval time.Duration) error {
	for profileName, profileData := range configFile.Profiles {
		if err := applyInlineProfileEntry(registry, profileLoader, configFile, defaultFlushInterval, profileName, profileData); err != nil {
			return err
		}
	}
	return nil
}

func applyInlineProfileEntry(
	registry *SamplerRegistry,
	profileLoader *ProfileLoader,
	configFile *SamplerConfigFile,
	defaultFlushInterval time.Duration,
	profileName string,
	profileData map[string]any,
) error {
	profileBytes, err := yaml.Marshal(profileData)
	if err != nil {
		return errfmt.Errorf("failed to marshal inline profile %s: %w", profileName, err)
	}

	var samplerProfile SamplerProfile
	if err := yaml.Unmarshal(profileBytes, &samplerProfile); err != nil {
		return errfmt.Errorf("failed to parse inline profile %s: %w", profileName, err)
	}

	if err := normalizeInlineProfileNamespace(profileName, &samplerProfile); err != nil {
		return err
	}

	samplerProfile.ResolvedSpec = make(map[string]any, len(samplerProfile.Spec))
	for k, v := range samplerProfile.Spec {
		samplerProfile.ResolvedSpec[k] = v
	}

	if samplerProfile.Extends != emptyValue {
		parentProfile, err := profileLoader.LoadProfile(samplerProfile.Extends)
		if err != nil {
			return errfmt.Errorf("failed to load parent profile %s for inline profile %s: %w", samplerProfile.Extends, profileName, err)
		}
		for k, v := range parentProfile.ResolvedSpec {
			if _, exists := samplerProfile.ResolvedSpec[k]; !exists {
				samplerProfile.ResolvedSpec[k] = v
			}
		}
	}

	if err := applySamplerProfile(registry, &samplerProfile, configFile, defaultFlushInterval); err != nil {
		return errfmt.Errorf("failed to apply inline profile %s: %w", profileName, err)
	}
	return nil
}

func normalizeInlineProfileNamespace(profileName string, samplerProfile *SamplerProfile) error {
	expectedNamespaceID := paths.MetricsNamespaceID
	if samplerProfile.NamespaceID == emptyValue {
		samplerProfile.NamespaceID = expectedNamespaceID
	}
	if samplerProfile.NamespaceID == expectedNamespaceID {
		return nil
	}
	// Accept legacy prefixes as long as the suffix matches, then normalize.
	if strings.HasSuffix(samplerProfile.NamespaceID, ":kernel:metrics") {
		samplerProfile.NamespaceID = expectedNamespaceID
		return nil
	}
	return errfmt.Errorf("inline profile %s has invalid namespace_id: %s (expected %s)",
		profileName, samplerProfile.NamespaceID, expectedNamespaceID)
}

func applyLegacySamplerConfigs(registry *SamplerRegistry, configFile *SamplerConfigFile, defaultFlushInterval time.Duration) error {
	for _, samplerConfig := range configFile.Samplers {
		flushInterval := defaultFlushInterval
		if samplerConfig.FlushInterval != emptyValue {
			parsed, err := time.ParseDuration(samplerConfig.FlushInterval)
			if err != nil {
				return errfmt.Errorf("invalid flush_interval for %s: %w", samplerConfig.ObjectKind, err)
			}
			flushInterval = parsed
		}

		batchSize := samplerConfig.BatchSize
		if batchSize == 0 {
			batchSize = configFile.Defaults.BatchSize
		}

		maxBatchSize := samplerConfig.MaxBatchSize
		if maxBatchSize == 0 {
			maxBatchSize = configFile.Defaults.MaxBatchSize
		}

		enabled := samplerConfig.Enabled
		if !configFile.Defaults.Enabled {
			enabled = false // Global disable overrides
		}
		if !isObjectKindAllowedByOptLists(configFile, samplerConfig.ObjectKind) {
			enabled = false
		}

		groupByObjectID := samplerConfig.GroupByObjectID
		if !samplerConfig.GroupByObjectID && !configFile.Defaults.GroupByObjectID {
			groupByObjectID = configFile.Defaults.GroupByObjectID
		}

		samplerCfg := &SamplerConfig{
			Enabled:         enabled,
			BatchSize:       batchSize,
			MaxBatchSize:    maxBatchSize,
			FlushInterval:   flushInterval,
			GroupByObjectID: groupByObjectID,
			MetricType:      samplerConfig.MetricType,
			ObjectKind:      samplerConfig.ObjectKind,
			FieldName:       samplerConfig.FieldName,
		}

		if err := registry.RegisterSampler(samplerCfg); err != nil {
			return errfmt.Errorf("failed to register sampler for %s: %w", samplerConfig.ObjectKind, err)
		}
	}
	return nil
}

func isObjectKindAllowedByOptLists(configFile *SamplerConfigFile, objectKind string) bool {
	if contains(configFile.OptOut, objectKind) {
		return false
	}
	if len(configFile.OptIn) > 0 && !contains(configFile.OptIn, objectKind) {
		return false
	}
	return true
}

type parsedSamplerProfile struct {
	flushInterval   time.Duration
	batchSize       int
	maxBatchSize    int
	enabled         bool
	groupByObjectID bool
	metricType      string
	appliesTo       []string
	isDefault       bool
}

func parseSamplerProfile(spec map[string]any, configFile *SamplerConfigFile, defaultFlushInterval time.Duration) (*parsedSamplerProfile, error) {
	flushInterval := defaultFlushInterval
	if flushIntervalStr := objects.GetString(spec, objects.FieldKeyFlushInterval); flushIntervalStr != emptyValue {
		parsed, err := time.ParseDuration(flushIntervalStr)
		if err != nil {
			return nil, errfmt.Newf("invalid flush_interval").Wrap(err)
		}
		flushInterval = parsed
	}

	batchSize := configFile.Defaults.BatchSize
	if bs, ok := spec[objects.FieldKeyBatchSize].(int); ok && bs > 0 {
		batchSize = bs
	}

	maxBatchSize := configFile.Defaults.MaxBatchSize
	if mbs, ok := spec[objects.FieldKeyMaxBatchSize].(int); ok && mbs > 0 {
		maxBatchSize = mbs
	}

	enabled := configFile.Defaults.Enabled
	if e, ok := spec[objects.FieldKeyEnabled].(bool); ok {
		enabled = e
	}

	groupByObjectID := configFile.Defaults.GroupByObjectID
	if gboid, ok := spec[objects.FieldKeyGroupByObjectID].(bool); ok {
		groupByObjectID = gboid
	}

	metricType := MetricTypeSystem
	if mt := objects.GetString(spec, objects.FieldKeyMetricType); mt != emptyValue {
		metricType = mt
	}

	var appliesTo []string
	if at, ok := spec[objects.FieldKeyAppliesTo].([]any); ok {
		for _, item := range at {
			if str, ok := item.(string); ok {
				appliesTo = append(appliesTo, str)
			}
		}
	}

	isDefault := false
	if id, ok := spec[objects.FieldKeyIsDefault].(bool); ok {
		isDefault = id
	}

	return &parsedSamplerProfile{
		flushInterval:   flushInterval,
		batchSize:       batchSize,
		maxBatchSize:    maxBatchSize,
		enabled:         enabled,
		groupByObjectID: groupByObjectID,
		metricType:      metricType,
		appliesTo:       appliesTo,
		isDefault:       isDefault,
	}, nil
}

// applySamplerProfile applies a metrics sampler profile to the registry
func applySamplerProfile(registry *SamplerRegistry, samplerProfile *SamplerProfile, configFile *SamplerConfigFile, defaultFlushInterval time.Duration) error {
	parsed, err := parseSamplerProfile(samplerProfile.ResolvedSpec, configFile, defaultFlushInterval)
	if err != nil {
		return err
	}

	if len(parsed.appliesTo) == 0 && !parsed.isDefault {
		return nil
	}
	if parsed.isDefault {
		// Default profile is stored/applied elsewhere when no specific profile matches.
		return nil
	}

	for _, objectKind := range parsed.appliesTo {
		if !isObjectKindAllowedByOptLists(configFile, objectKind) {
			continue
		}

		samplerCfg := &SamplerConfig{
			Enabled:         parsed.enabled,
			BatchSize:       parsed.batchSize,
			MaxBatchSize:    parsed.maxBatchSize,
			FlushInterval:   parsed.flushInterval,
			GroupByObjectID: parsed.groupByObjectID,
			MetricType:      parsed.metricType,
			ObjectKind:      objectKind,
			FieldName:       "",
		}

		if err := registry.RegisterSampler(samplerCfg); err != nil {
			return errfmt.Errorf("failed to register sampler from profile %s for %s: %w", samplerProfile.Name, objectKind, err)
		}
	}

	return nil
}

// contains checks if a string slice contains a value
func contains(slice []string, value string) bool {
	for _, s := range slice {
		if s == value {
			return true
		}
	}
	return false
}

// ShouldUseSampling determines if sampling should be used for an object kind
func ShouldUseSampling(config *SamplerConfigFile, objectKind string) bool {
	// Check opt-out list
	if contains(config.OptOut, objectKind) {
		return false
	}

	// Check opt-in list (if not empty, only listed kinds are enabled)
	if len(config.OptIn) > 0 {
		return contains(config.OptIn, objectKind)
	}

	// Default: enabled if global defaults are enabled
	return config.Defaults.Enabled
}
