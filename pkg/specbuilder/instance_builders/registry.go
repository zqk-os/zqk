package instance_builders

import (
	"sync"
)

var (
	globalInstanceBuilderRegistry   *VersionedInstanceBuilderRegistry
	globalInstanceBuilderRegistryMu sync.RWMutex
)

func init() {
	globalInstanceBuilderRegistry = NewVersionedInstanceBuilderRegistry(nil)
}

// RegisterBuilder registers a builder. Files already generated under bldr_instance_v1
// still call this from init. New generator output does not. Callers use NewForKind.
func RegisterBuilder(builder InstanceBuilder) {
	GetGlobalRegistry().Register(builder)
}

// GetGlobalRegistry returns the global instance builder registry
// Note: This requires setting the spec registry first via SetSpecRegistry
func GetGlobalRegistry() *VersionedInstanceBuilderRegistry {
	globalInstanceBuilderRegistryMu.Lock()
	defer globalInstanceBuilderRegistryMu.Unlock()
	if globalInstanceBuilderRegistry == nil {
		globalInstanceBuilderRegistry = NewVersionedInstanceBuilderRegistry(nil)
	}
	return globalInstanceBuilderRegistry
}

// SetSpecRegistry sets the spec builder registry for the global instance builder registry
// This allows instance builders to reference spec builders
func SetSpecRegistry(specRegistry SpecBuilderRegistryInterface) {
	globalInstanceBuilderRegistryMu.Lock()
	defer globalInstanceBuilderRegistryMu.Unlock()
	if globalInstanceBuilderRegistry == nil {
		globalInstanceBuilderRegistry = NewVersionedInstanceBuilderRegistry(specRegistry)
	} else {
		globalInstanceBuilderRegistry.mu.Lock()
		globalInstanceBuilderRegistry.specRegistry = specRegistry
		globalInstanceBuilderRegistry.mu.Unlock()
	}
}
