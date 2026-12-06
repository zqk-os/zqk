package storage

import "sync"

// ObjectIDCacheProvider defines the interface for the object ID cache used by storage
type ObjectIDCacheProvider interface {
	GetFilePathsForKind(kind string) []string
	LocateObject(id string) (kind string, filePath string, found bool)
}

var (
	globalCacheProviderMu sync.RWMutex
	globalCacheProvider   ObjectIDCacheProvider
)

// GetGlobalCacheProvider returns the global cache provider
func GetGlobalCacheProvider() ObjectIDCacheProvider {
	globalCacheProviderMu.RLock()
	defer globalCacheProviderMu.RUnlock()
	return globalCacheProvider
}

// SetGlobalCacheProvider sets the global cache provider
func SetGlobalCacheProvider(provider ObjectIDCacheProvider) {
	globalCacheProviderMu.Lock()
	defer globalCacheProviderMu.Unlock()
	globalCacheProvider = provider
}
