package system

import (
	"github.com/spf13/cobra"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
)

// Injectable DI providers for Wave 10 system helpers and commands.
var (
	wave10StorageContextProvider     = pkgctx.NewStorageContext
	wave10FileCASProvider            = filecas.NewContentAddressableStorage
	wave10StorageCASProvider         = storage.NewContentAddressableStorage
	wave10ServiceManagerProvider     = service.NewManager
	wave10StorageAuditRouterProvider = coordination.NewStorageAuditRouter
)

func wave10StorageContext() *pkgctx.StorageContext {
	return wave10StorageContextProvider()
}

func wave10OpenFileCAS(dir, kind string) *filecas.ContentAddressableStorage {
	return wave10FileCASProvider(dir, kind)
}

func wave10OpenStorageCAS(dir, kind string) *storage.ContentAddressableStorage {
	return wave10StorageCASProvider(dir, kind)
}

func wave10ResolveServiceManager() *service.Manager {
	return wave10ServiceManagerProvider()
}

func wave10CreateAuditRouter(projectRoot string, sp storage.ObjectStorageProvider) *coordination.StorageAuditRouter {
	return wave10StorageAuditRouterProvider(projectRoot, sp)
}

func wave10OptionalFlagString(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return emptyValue
	}
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return emptyValue
	}
	return val
}

func wave10OptionalFlagBool(cmd *cobra.Command, name string) bool {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		logging.LogSwallowedError(err)
		return false
	}
	return val
}
