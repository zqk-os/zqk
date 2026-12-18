package config

import "strings"

const (
	// SystemProfileFull is the default full Knowledge Kernel workspace profile.
	SystemProfileFull = "full"
	// SystemProfileLite is the zero-bloat progressive-disclosure profile enabling
	// zgrep, refactor, and metrics without seeding the full .zqk/process graph.
	SystemProfileLite = "lite"
)

// ProfileCapabilities summarizes the active workspace capabilities derived from
// the configured system profile and explicit feature overrides.
type ProfileCapabilities struct {
	Profile      string `json:"profile" yaml:"profile"`
	Zgrep        bool   `json:"zgrep" yaml:"zgrep"`
	Refactor     bool   `json:"refactor" yaml:"refactor"`
	Metrics      bool   `json:"metrics" yaml:"metrics"`
	ProcessGraph bool   `json:"process_graph" yaml:"process_graph"`
}

// SystemProfile returns the normalized workspace profile ("lite" or "full").
func (c *ZqkConfig) SystemProfile() string {
	if c == nil || c.System.Profile == nil {
		return SystemProfileFull
	}
	trimmed := strings.ToLower(strings.TrimSpace(*c.System.Profile))
	if trimmed == SystemProfileLite {
		return SystemProfileLite
	}
	return SystemProfileFull
}

// IsLiteProfile reports whether the config uses the progressive-disclosure lite profile.
func (c *ZqkConfig) IsLiteProfile() bool {
	return c != nil && c.SystemProfile() == SystemProfileLite
}

// Capabilities resolves effective feature capabilities for the config's profile.
func (c *ZqkConfig) Capabilities() ProfileCapabilities {
	profile := c.SystemProfile()
	caps := ProfileCapabilities{
		Profile:      profile,
		Zgrep:        true,
		Refactor:     true,
		Metrics:      true,
		ProcessGraph: profile != SystemProfileLite,
	}
	if c == nil {
		return caps
	}
	if c.Features.Zgrep != nil {
		caps.Zgrep = *c.Features.Zgrep
	}
	if c.Features.Refactor != nil {
		caps.Refactor = *c.Features.Refactor
	}
	if c.Features.Metrics != nil {
		caps.Metrics = *c.Features.Metrics
	}
	if c.Features.ProcessGraph != nil {
		caps.ProcessGraph = *c.Features.ProcessGraph
	}
	return caps
}

// IsLiteProfileForRoot reports whether the project at projectRoot is configured with system.profile=lite.
func IsLiteProfileForRoot(projectRoot string) bool {
	return LoadForRoot(projectRoot).IsLiteProfile()
}

// CapabilitiesForRoot returns the resolved ProfileCapabilities for projectRoot.
func CapabilitiesForRoot(projectRoot string) ProfileCapabilities {
	return LoadForRoot(projectRoot).Capabilities()
}
