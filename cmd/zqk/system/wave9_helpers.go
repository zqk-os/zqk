package system

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/hivemind"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/storage"
)

// Injectable DI providers for Wave 9 cmd/zqk/system files.
// Tests may override these package-level functions to inject fakes without
// coupling callers to concrete constructors.
var (
	wave9StorageFactoryProvider       = storage.NewStorageFactory
	wave9CASProvider                  = storage.NewContentAddressableStorage
	wave9HostServiceManagerProvider   = service.NewManager
	wave9OrchestrationManagerProvider = orchestration.NewManager
)

type wave9ShutdownCloser interface {
	Shutdown(context.Context) error
}

func openWave9StorageFactory(ctx context.Context, projectRoot string) (*storage.StorageFactory, error) {
	return wave9StorageFactoryProvider(ctx, projectRoot)
}

func openWave9CAS(kindDir, kind string) *storage.ContentAddressableStorage {
	return wave9CASProvider(kindDir, kind)
}

func resolveWave9HostServiceManager() *service.Manager {
	return wave9HostServiceManagerProvider()
}

func buildWave9OrchestrationManager(
	negotiator scheduler.PolicyNegotiator,
	memoryStore hivemind.MemoryStore,
	store storage.ObjectStorageProvider,
) *orchestration.Manager {
	return wave9OrchestrationManagerProvider(negotiator, memoryStore, store)
}

func wave9LogWarn(logger any, msg, fieldKey, fieldVal string, err error) {
	switch l := logger.(type) {
	case *logging.EventLogger:
		if l != nil {
			logging.FluentEvent(l).Warn(msg).
				String(fieldKey, fieldVal).
				WithError(err).
				Log()
		}
	case logging.Logger:
		if l != nil {
			logging.Fluent(l).Warn(msg).
				String(fieldKey, fieldVal).
				WithError(err).
				Log()
		}
	}
}

func wave9ShutdownBestEffort(ctx context.Context, closer wave9ShutdownCloser, logger any, scope string) {
	if closer == nil {
		return
	}
	if err := closer.Shutdown(ctx); err != nil {
		wave9LogWarn(logger, "Failed to shut down storage cleanly", "scope", scope, err)
	}
}

func wave9OptionalBoolFlag(cmd *cobra.Command, name string, logger any) bool {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return false
	}
	val, err := cmd.Flags().GetBool(name)
	if err != nil {
		wave9LogWarn(logger, "Failed to read boolean flag; using default", "flag", name, err)
		return false
	}
	return val
}

func wave9OptionalStringFlag(cmd *cobra.Command, name string, logger any) string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return ""
	}
	val, err := cmd.Flags().GetString(name)
	if err != nil {
		wave9LogWarn(logger, "Failed to read string flag; using default", "flag", name, err)
		return ""
	}
	return val
}

func wave9OptionalIntFlag(cmd *cobra.Command, name string, logger any) int {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return 0
	}
	val, err := cmd.Flags().GetInt(name)
	if err != nil {
		wave9LogWarn(logger, "Failed to read int flag; using default", "flag", name, err)
		return 0
	}
	return val
}
