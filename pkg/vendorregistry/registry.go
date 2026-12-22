package vendorregistry

import (
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Canonical vendor identifiers supported across ZQK host adapters, prompt
// profiles, workspace detection, and usage ingestion.
const (
	VendorClaudeCode  = "claude_code"
	VendorAntigravity = "antigravity"
	VendorCursor      = "cursor"
	VendorGrokBuild   = "grok_build"
	VendorCline       = "cline"
	VendorRooCode     = "roo_code"
	VendorZed         = "zed"
	VendorContinue    = "continue"
	VendorAider       = "aider"
	VendorWindsurf    = "windsurf"
	VendorGeneric     = "generic"

	// DefaultModelAlias is the universal fallback model alias when no
	// vendor- or tier-specific mapping applies.
	DefaultModelAlias = "inherit"

	ideCompositeVendor = "ide"
)

var (
	// ErrNilRegistry is returned when mutating a nil *Registry receiver.
	ErrNilRegistry = errors.New("vendorregistry: nil registry")
	// ErrEmptyVendorID is returned when registering a descriptor with an empty ID.
	ErrEmptyVendorID = errors.New("vendorregistry: vendor ID must not be empty")
)

// CapabilityDescriptor describes a canonical agent/host vendor, its accepted
// aliases, adapter vendor name, model-tier alias table, capability flags, and
// environment/workspace detection markers.
//
// Lookup and List always return defensive copies so callers cannot mutate
// registry state.
type CapabilityDescriptor struct {
	ID                    string
	DisplayName           string
	Aliases               []string
	AdapterVendor         string
	ModelAliases          map[string]string
	DefaultModelAlias     string
	SupportsPromptProfile bool
	SupportsUsageIngest   bool
	EnvMarkers            []string
	ProjectMarkers        []string
}

// Registry is a concurrency-safe catalog of vendor capability descriptors and
// alias mappings.
type Registry struct {
	mu      sync.RWMutex
	vendors map[string]CapabilityDescriptor
	aliases map[string]string
}

var defaultRegistry = NewRegistry()

// Default returns the package-level default Registry pre-populated with all
// built-in canonical vendors and aliases.
func Default() *Registry {
	return defaultRegistry
}

// NewRegistry constructs a new Registry pre-populated with all built-in
// canonical vendors, aliases, model-tier mappings, and detection markers.
func NewRegistry() *Registry {
	r := &Registry{
		vendors: make(map[string]CapabilityDescriptor, 11),
		aliases: make(map[string]string, 24),
	}
	for _, desc := range builtinDescriptors() {
		normalized := normalizeDescriptor(desc)
		r.storeLocked(normalized)
	}
	return r
}

func builtinDescriptors() []CapabilityDescriptor {
	return append(builtinPromptHostDescriptors(), builtinEcosystemDescriptors()...)
}

func builtinPromptHostDescriptors() []CapabilityDescriptor {
	return []CapabilityDescriptor{
		{
			ID:            VendorClaudeCode,
			DisplayName:   "Claude Code",
			Aliases:       []string{"claude-code", "claude"},
			AdapterVendor: "anthropic",
			ModelAliases: map[string]string{
				"fast":     "haiku",
				"standard": "sonnet",
				"heavy":    "opus",
				"local":    DefaultModelAlias,
				"inherit":  DefaultModelAlias,
			},
			DefaultModelAlias:     DefaultModelAlias,
			SupportsPromptProfile: true,
			SupportsUsageIngest:   true,
			EnvMarkers:            []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT"},
			ProjectMarkers:        []string{".mcp.json"},
		},
		{
			ID:            VendorAntigravity,
			DisplayName:   "Antigravity",
			Aliases:       []string{"agent"},
			AdapterVendor: "google",
			ModelAliases: map[string]string{
				"fast":     "flash",
				"standard": DefaultModelAlias,
				"heavy":    "pro",
				"local":    DefaultModelAlias,
				"inherit":  DefaultModelAlias,
			},
			DefaultModelAlias:     DefaultModelAlias,
			SupportsPromptProfile: true,
			SupportsUsageIngest:   false,
			ProjectMarkers:        []string{".agent", "ANTIGRAVITY.md"},
		},
		{
			ID:                    VendorCursor,
			DisplayName:           "Cursor",
			AdapterVendor:         "cursor",
			DefaultModelAlias:     DefaultModelAlias,
			SupportsPromptProfile: true,
			SupportsUsageIngest:   false,
			ProjectMarkers:        []string{".cursor", ".cursorrules", ".ide", ".iderules"},
		},
		{
			ID:                    VendorGrokBuild,
			DisplayName:           "Grok Build",
			Aliases:               []string{"grok-build", "grok"},
			AdapterVendor:         "grok_build",
			DefaultModelAlias:     DefaultModelAlias,
			SupportsPromptProfile: true,
			SupportsUsageIngest:   false,
			ProjectMarkers:        []string{".grok"},
		},
		{
			ID:            VendorGeneric,
			DisplayName:   "Generic",
			AdapterVendor: "generic",
			ModelAliases: map[string]string{
				"fast":     DefaultModelAlias,
				"standard": DefaultModelAlias,
				"heavy":    DefaultModelAlias,
				"local":    DefaultModelAlias,
				"inherit":  DefaultModelAlias,
			},
			DefaultModelAlias:     DefaultModelAlias,
			SupportsPromptProfile: true,
			SupportsUsageIngest:   false,
		},
	}
}

func builtinEcosystemDescriptors() []CapabilityDescriptor {
	return []CapabilityDescriptor{
		{
			ID:                VendorCline,
			DisplayName:       "Cline",
			AdapterVendor:     "cline",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".clinerules", ".cline"},
		},
		{
			ID:                VendorRooCode,
			DisplayName:       "Roo Code",
			Aliases:           []string{"roo", "roo-code"},
			AdapterVendor:     "roo_code",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".roorules", ".roo"},
		},
		{
			ID:                VendorZed,
			DisplayName:       "Zed",
			AdapterVendor:     "zed",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".zed", ".rules"},
		},
		{
			ID:                VendorContinue,
			DisplayName:       "Continue",
			AdapterVendor:     "continue",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".continue", ".continuerules"},
		},
		{
			ID:                VendorAider,
			DisplayName:       "Aider",
			AdapterVendor:     "aider",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".aider.conf.yml", "CONVENTIONS.md"},
		},
		{
			ID:                VendorWindsurf,
			DisplayName:       "Windsurf",
			Aliases:           []string{"codeium"},
			AdapterVendor:     "codeium",
			DefaultModelAlias: DefaultModelAlias,
			ProjectMarkers:    []string{".windsurfrules", ".windsurf"},
		},
	}
}

// Register adds or replaces a vendor CapabilityDescriptor and binds its
// canonical ID and aliases. It fails closed on a nil receiver or empty ID.
func (r *Registry) Register(desc CapabilityDescriptor) error {
	if r == nil {
		return ErrNilRegistry
	}
	if normalizeKey(desc.ID) == "" {
		return ErrEmptyVendorID
	}
	normalized := normalizeDescriptor(desc)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vendors == nil {
		r.vendors = make(map[string]CapabilityDescriptor)
	}
	if r.aliases == nil {
		r.aliases = make(map[string]string)
	}
	r.storeLocked(normalized)
	return nil
}

func (r *Registry) storeLocked(desc CapabilityDescriptor) {
	if prev, exists := r.vendors[desc.ID]; exists {
		for _, oldAlias := range prev.Aliases {
			if target, ok := r.aliases[oldAlias]; ok && target == desc.ID {
				delete(r.aliases, oldAlias)
			}
		}
	}
	r.vendors[desc.ID] = desc
	r.aliases[desc.ID] = desc.ID
	for _, alias := range desc.Aliases {
		r.aliases[alias] = desc.ID
	}
}

// Normalize canonicalizes raw against all registered vendor IDs and aliases
// (trimmed and case-insensitive). Empty/whitespace input returns "". Unknown
// non-empty values return their lower-trimmed form to preserve caller behavior.
func (r *Registry) Normalize(raw string) string {
	key := normalizeKey(raw)
	if key == "" || r == nil {
		return key
	}
	r.mu.RLock()
	canonical, ok := r.aliases[key]
	r.mu.RUnlock()
	if ok {
		return canonical
	}
	return key
}

// Lookup returns a defensive copy of the CapabilityDescriptor matching raw (by
// canonical ID or registered alias). Returns (zero, false) if unregistered.
func (r *Registry) Lookup(raw string) (CapabilityDescriptor, bool) {
	key := normalizeKey(raw)
	if key == "" || r == nil {
		return CapabilityDescriptor{}, false
	}
	r.mu.RLock()
	canonical, ok := r.aliases[key]
	if !ok {
		r.mu.RUnlock()
		return CapabilityDescriptor{}, false
	}
	desc, ok := r.vendors[canonical]
	if !ok {
		r.mu.RUnlock()
		return CapabilityDescriptor{}, false
	}
	copied := cloneDescriptor(desc)
	r.mu.RUnlock()
	return copied, true
}

// List returns defensive copies of all registered CapabilityDescriptors in
// deterministic ascending order by canonical ID.
func (r *Registry) List() []CapabilityDescriptor {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	ids := make([]string, 0, len(r.vendors))
	for id := range r.vendors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]CapabilityDescriptor, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneDescriptor(r.vendors[id]))
	}
	r.mu.RUnlock()
	return out
}

// ResolveModelAlias resolves a vendor-neutral model tier (e.g., "fast",
// "standard", "heavy", "local", "inherit") to the host's configured model
// alias, defaulting to DefaultModelAlias ("inherit").
func (r *Registry) ResolveModelAlias(rawVendor, tier string) string {
	desc, ok := r.Lookup(rawVendor)
	if !ok {
		return DefaultModelAlias
	}
	tierKey := normalizeKey(tier)
	if tierKey != "" {
		if alias, found := desc.ModelAliases[tierKey]; found && alias != "" {
			return alias
		}
	}
	if desc.DefaultModelAlias != "" {
		return desc.DefaultModelAlias
	}
	return DefaultModelAlias
}

// SupportsPromptProfile reports whether raw resolves to a registered vendor
// that supports tailored prompt profiles.
func (r *Registry) SupportsPromptProfile(raw string) bool {
	desc, ok := r.Lookup(raw)
	return ok && desc.SupportsPromptProfile
}

// SupportsUsageIngest reports whether raw resolves to a registered vendor that
// supports host usage transcript ingestion.
func (r *Registry) SupportsUsageIngest(raw string) bool {
	desc, ok := r.Lookup(raw)
	return ok && desc.SupportsUsageIngest
}

// AdapterVendors returns the ordered list of adapter vendor names associated
// with rawVendor. The composite "ide" token expands to ["generic", "cursor"];
// registered single vendors resolve to their configured AdapterVendor.
func (r *Registry) AdapterVendors(rawVendor string) []string {
	key := normalizeKey(rawVendor)
	if key == "" {
		return nil
	}
	if key == ideCompositeVendor {
		return []string{VendorGeneric, VendorCursor}
	}
	if desc, ok := r.Lookup(key); ok {
		if desc.AdapterVendor != "" {
			return []string{desc.AdapterVendor}
		}
		return []string{desc.ID}
	}
	return []string{key}
}

// Normalize delegates to Default().Normalize(raw).
func Normalize(raw string) string {
	return defaultRegistry.Normalize(raw)
}

// Lookup delegates to Default().Lookup(raw).
func Lookup(raw string) (CapabilityDescriptor, bool) {
	return defaultRegistry.Lookup(raw)
}

// List delegates to Default().List().
func List() []CapabilityDescriptor {
	return defaultRegistry.List()
}

// ResolveModelAlias delegates to Default().ResolveModelAlias(rawVendor, tier).
func ResolveModelAlias(rawVendor, tier string) string {
	return defaultRegistry.ResolveModelAlias(rawVendor, tier)
}

// SupportsPromptProfile delegates to Default().SupportsPromptProfile(raw).
func SupportsPromptProfile(raw string) bool {
	return defaultRegistry.SupportsPromptProfile(raw)
}

// SupportsUsageIngest delegates to Default().SupportsUsageIngest(raw).
func SupportsUsageIngest(raw string) bool {
	return defaultRegistry.SupportsUsageIngest(raw)
}

// AdapterVendors delegates to Default().AdapterVendors(rawVendor).
func AdapterVendors(rawVendor string) []string {
	return defaultRegistry.AdapterVendors(rawVendor)
}

func normalizeKey(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func normalizeDescriptor(desc CapabilityDescriptor) CapabilityDescriptor {
	id := normalizeKey(desc.ID)
	adapterVendor := normalizeKey(desc.AdapterVendor)
	if adapterVendor == "" {
		adapterVendor = id
	}
	defaultAlias := strings.TrimSpace(desc.DefaultModelAlias)
	if defaultAlias == "" {
		defaultAlias = DefaultModelAlias
	}

	var aliases []string
	if len(desc.Aliases) > 0 {
		seen := map[string]struct{}{id: {}}
		aliases = make([]string, 0, len(desc.Aliases))
		for _, a := range desc.Aliases {
			norm := normalizeKey(a)
			if norm == "" {
				continue
			}
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			aliases = append(aliases, norm)
		}
	}

	var modelAliases map[string]string
	if len(desc.ModelAliases) > 0 {
		modelAliases = make(map[string]string, len(desc.ModelAliases))
		for k, v := range desc.ModelAliases {
			tier := normalizeKey(k)
			alias := strings.TrimSpace(v)
			if tier != "" && alias != "" {
				modelAliases[tier] = alias
			}
		}
	}

	return CapabilityDescriptor{
		ID:                    id,
		DisplayName:           strings.TrimSpace(desc.DisplayName),
		Aliases:               aliases,
		AdapterVendor:         adapterVendor,
		ModelAliases:          modelAliases,
		DefaultModelAlias:     defaultAlias,
		SupportsPromptProfile: desc.SupportsPromptProfile,
		SupportsUsageIngest:   desc.SupportsUsageIngest,
		EnvMarkers:            normalizeMarkers(desc.EnvMarkers),
		ProjectMarkers:        normalizeMarkers(desc.ProjectMarkers),
	}
}

func normalizeMarkers(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func cloneDescriptor(desc CapabilityDescriptor) CapabilityDescriptor {
	copied := desc
	copied.Aliases = slices.Clone(desc.Aliases)
	copied.ModelAliases = maps.Clone(desc.ModelAliases)
	copied.EnvMarkers = slices.Clone(desc.EnvMarkers)
	copied.ProjectMarkers = slices.Clone(desc.ProjectMarkers)
	return copied
}
