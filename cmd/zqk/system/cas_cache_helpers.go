package system

import (
	"context"

	"github.com/zqk-os/zqk/pkg/storage"
	cleanupsvc "github.com/zqk-os/zqk/pkg/systemservice/cleanup"
)

// getCachedCASForKind returns a CAS instance for the kind from the global storage provider cache
// when projectRoot is non-empty, delegating to pkg/systemservice/cleanup.
func getCachedCASForKind(ctx context.Context, projectRoot, kind string) (*storage.ContentAddressableStorage, bool) {
	return cleanupsvc.GetCachedCASForKind(ctx, projectRoot, kind)
}
