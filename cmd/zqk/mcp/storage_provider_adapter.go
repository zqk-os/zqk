package mcp

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	pkgmcp "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// mcpStorageContext aliases pkgctx.StorageContext so storageProviderAdapter satisfies
// pkgmcp.StorageProvider without coupling the method signature directly to a foreign concrete struct.
type mcpStorageContext = pkgctx.StorageContext

// storageProviderAdapter adapts storage.ObjectStorageProvider to pkg/mcp.StorageProvider
// so the MCP server can list and create objects without importing storage in pkg/mcp.
type storageProviderAdapter struct {
	storage storage.ObjectStorageProvider
}

// NewStorageProviderAdapter returns a pkg/mcp.StorageProvider that delegates to the given storage.
func NewStorageProviderAdapter(s storage.ObjectStorageProvider) pkgmcp.StorageProvider {
	if s == nil {
		return nil
	}
	return &storageProviderAdapter{storage: s}
}

// ProvideStorageProvider adapts storage.ObjectStorageProvider to pkg/mcp.StorageProvider for DI callers.
func ProvideStorageProvider(s storage.ObjectStorageProvider) pkgmcp.StorageProvider {
	return NewStorageProviderAdapter(s)
}

// List implements pkgmcp.StorageProvider.
func (a *storageProviderAdapter) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *mcpStorageContext, filter any) (any, error) {
	lf := a.filterToListFilter(filter)
	result, err := a.storage.List(ctx, secCtx, storageCtx, lf)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"objects": result.Objects,
		"meta":    result.Meta,
	}, nil
}

// Create implements pkgmcp.StorageProvider.
func (a *storageProviderAdapter) Create(ctx context.Context, secCtx *pkgctx.SecurityContext, obj map[string]any) error {
	return a.storage.Create(ctx, secCtx, obj)
}

// Read implements pkgmcp.StorageProvider.
func (a *storageProviderAdapter) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	return a.storage.Read(ctx, secCtx, id)
}

func (a *storageProviderAdapter) filterToListFilter(filter any) storage.ListFilter {
	lf := storage.ListFilter{}
	if m, ok := filter.(map[string]any); ok {
		if k, ok := m[objects.FieldKeyKind].(string); ok {
			lf.Kind = k
		}
		if f, ok := m["filters"].(map[string]any); ok {
			lf.Filters = f
		}
	}
	return lf
}
