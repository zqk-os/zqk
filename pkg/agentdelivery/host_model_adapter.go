package agentdelivery

import (
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/router"
)

// DefaultModelAlias is the universal fallback model alias when no host-specific mapping applies.
const DefaultModelAlias = "inherit"

// HostModelAdapter maps vendor-neutral router.ModelTier values to host-specific model aliases.
// Vendor-specific model names are intentionally isolated in this thin adapter layer, keeping
// the core routing engine (pkg/router) strictly vendor-neutral.
type HostModelAdapter interface {
	HostVendor() string
	ResolveModelAlias(tier router.ModelTier) string
}

// StaticHostModelAdapter implements HostModelAdapter using an immutable tier-to-alias table.
type StaticHostModelAdapter struct {
	vendor   string
	aliases  map[router.ModelTier]string
	fallback string
}

// NewStaticHostModelAdapter creates a HostModelAdapter backed by a static tier mapping.
func NewStaticHostModelAdapter(vendor string, aliases map[router.ModelTier]string, fallback string) *StaticHostModelAdapter {
	copied := make(map[router.ModelTier]string, len(aliases))
	for k, v := range aliases {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			copied[k] = trimmed
		}
	}
	fb := strings.TrimSpace(fallback)
	if fb == "" {
		fb = DefaultModelAlias
	}
	return &StaticHostModelAdapter{
		vendor:   NormalizeHostVendor(vendor),
		aliases:  copied,
		fallback: fb,
	}
}

// HostVendor returns the canonical host vendor identifier for this adapter.
func (a *StaticHostModelAdapter) HostVendor() string {
	return a.vendor
}

// ResolveModelAlias translates a vendor-neutral ModelTier into the host's model alias.
func (a *StaticHostModelAdapter) ResolveModelAlias(tier router.ModelTier) string {
	if a == nil {
		return DefaultModelAlias
	}
	if alias, ok := a.aliases[tier]; ok && alias != "" {
		return alias
	}
	return a.fallback
}

// HostModelAdapterRegistry stores thin HostModelAdapter implementations keyed by normalized host vendor.
type HostModelAdapterRegistry struct {
	mu       sync.RWMutex
	adapters map[string]HostModelAdapter
}

// NewHostModelAdapterRegistry constructs a registry pre-populated with built-in host adapters.
func NewHostModelAdapterRegistry() *HostModelAdapterRegistry {
	reg := &HostModelAdapterRegistry{
		adapters: make(map[string]HostModelAdapter),
	}
	reg.Register(NewStaticHostModelAdapter("claude_code", map[router.ModelTier]string{
		router.TierFast:     "haiku",
		router.TierStandard: "sonnet",
		router.TierHeavy:    "opus",
		router.TierLocal:    DefaultModelAlias,
		router.TierInherit:  DefaultModelAlias,
	}, DefaultModelAlias))
	reg.Register(NewStaticHostModelAdapter("antigravity", map[router.ModelTier]string{
		router.TierFast:     "flash",
		router.TierStandard: DefaultModelAlias,
		router.TierHeavy:    "pro",
		router.TierLocal:    DefaultModelAlias,
		router.TierInherit:  DefaultModelAlias,
	}, DefaultModelAlias))
	reg.Register(NewStaticHostModelAdapter("generic", map[router.ModelTier]string{
		router.TierFast:     DefaultModelAlias,
		router.TierStandard: DefaultModelAlias,
		router.TierHeavy:    DefaultModelAlias,
		router.TierLocal:    DefaultModelAlias,
		router.TierInherit:  DefaultModelAlias,
	}, DefaultModelAlias))
	return reg
}

// Register binds a HostModelAdapter for its canonical HostVendor().
func (r *HostModelAdapterRegistry) Register(adapter HostModelAdapter) {
	if r == nil || adapter == nil {
		return
	}
	vendor := NormalizeHostVendor(adapter.HostVendor())
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adapters[vendor] = adapter
}

// Resolve maps (hostVendor, tier) to a host-specific model alias, defaulting to "inherit".
func (r *HostModelAdapterRegistry) Resolve(hostVendor string, tier router.ModelTier) string {
	if r == nil {
		return DefaultModelAlias
	}
	vendor := NormalizeHostVendor(hostVendor)
	r.mu.RLock()
	adapter, ok := r.adapters[vendor]
	r.mu.RUnlock()
	if !ok || adapter == nil {
		return DefaultModelAlias
	}
	alias := strings.TrimSpace(adapter.ResolveModelAlias(tier))
	if alias == "" {
		return DefaultModelAlias
	}
	return alias
}

// NormalizeHostVendor canonicalizes host vendor aliases to registry keys.
func NormalizeHostVendor(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude_code", "claude-code", "claude":
		return "claude_code"
	case "antigravity", "agent":
		return "antigravity"
	case "", "generic":
		return "generic"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// DefaultHostModelRegistry is the package-level registry of thin host model adapters.
var DefaultHostModelRegistry = NewHostModelAdapterRegistry()

// ResolveHostModelAlias maps (hostVendor, tier) via DefaultHostModelRegistry.
func ResolveHostModelAlias(hostVendor string, tier router.ModelTier) string {
	return DefaultHostModelRegistry.Resolve(hostVendor, tier)
}
