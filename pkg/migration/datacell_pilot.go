package migration

import (
	"context"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/storage"
)

// KindStorageResolver resolves default and per-kind object storage backends.
type KindStorageResolver interface {
	GetStorage() storage.ObjectStorageProvider
	GetStorageForKind(kind string) storage.ObjectStorageProvider
}

// MigrateKindToGraph validates storage backends for migrating objects of kind to graph storage.
func MigrateKindToGraph(_ context.Context, factory KindStorageResolver, kind string) error {
	if factory == nil {
		return errfmt.Errorf("storage factory is nil")
	}
	fileStorage := factory.GetStorage()
	graphStorage := factory.GetStorageForKind(kind)
	if fileStorage == nil || graphStorage == nil {
		return errfmt.Errorf("storage backend unavailable for kind %q", kind)
	}

	// List files from File storage
	// (Placeholder for listing logic)
	// Create into Graph storage
	return nil
}
