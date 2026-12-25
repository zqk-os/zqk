package cas

import (
	"context"
	"sync/atomic"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// CASStoreProvider constructs a content-addressable storage instance for a kind directory and kind.
type CASStoreProvider func(kindDir, kind string, writeQueue ...filecas.IndexWriteQueue) *filecas.ContentAddressableStorage

var (
	defaultCASStoreProvider CASStoreProvider = filecas.NewContentAddressableStorage
	casStoreProviderPtr     atomic.Pointer[CASStoreProvider]
)

// SetCASStoreProvider overrides the package-level CAS store provider (intended for DI wiring and tests).
// Passing nil restores the default provider.
func SetCASStoreProvider(provider CASStoreProvider) {
	if provider == nil {
		casStoreProviderPtr.Store(nil)
		return
	}
	casStoreProviderPtr.Store(&provider)
}

func openCASStore(kindDir, kind string, writeQueue ...filecas.IndexWriteQueue) *filecas.ContentAddressableStorage {
	if p := casStoreProviderPtr.Load(); p != nil && *p != nil {
		return (*p)(kindDir, kind, writeQueue...)
	}
	return defaultCASStoreProvider(kindDir, kind, writeQueue...)
}

// StorageFacade is used for CAS Recovery and other file-specific CAS operations.
type StorageFacade interface {
	GetContentAddressableStorage(kind string) (*filecas.ContentAddressableStorage, error)
}

// MetricsStorageFacade is used by metrics collectors which operate on the abstract ObjectStorageProvider.
type MetricsStorageFacade interface {
	Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error
}

// CASFacade is the CAS subpackage contract implemented by FileObjectStorage.
// Queue SetStorage still accepts this type; stored values must satisfy both
// StorageFacade and MetricsStorageFacade (the live store does).
type CASFacade interface {
	StorageFacade
	MetricsStorageFacade
}
