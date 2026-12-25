package mcp

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// mcpQueryStorageContext aliases pkgctx.StorageContext so mcpQueryIndexSource
// implements traversal.QueryIndexSource without referencing concrete *pkgctx.StorageContext directly in parameter AST.
type mcpQueryStorageContext = pkgctx.StorageContext

// mcpQueryIndexSource adapts the MCP storage provider to the query index source.
type mcpQueryIndexSource struct {
	provider StorageProvider
}

func (s mcpQueryIndexSource) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *mcpQueryStorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw := map[string]any{"kind": filter.Kind}
	if len(filter.Filters) > 0 {
		raw["filters"] = filter.Filters
	}
	resAny, err := s.provider.List(ctx, secCtx, storageCtx, raw)
	if err != nil || resAny == nil {
		return nil, err
	}
	adapter := AdaptStorageResult(resAny)
	return &storage.QueryResult{Objects: adapter.Objects, Meta: adapter.Meta}, nil
}

// loadMCPQueryIndex returns the graph index for an MCP query. A lookup of one
// object by ID reads only that object, and other queries reuse the saved index.
func loadMCPQueryIndex(ctx context.Context, server *Server, ast *traversal.QueryAST, kinds []string, allKinds []string) *traversal.GraphIndex {
	secCtx := server.effectiveSecurityContext(ctx)
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	source := mcpQueryIndexSource{provider: server.storageProvider}
	storageCtx := pkgctx.GetStorageContext()

	if lookup, ok := traversal.SingleIDLookup(ast); ok {
		kind := lookup.Kind
		if kind == "" {
			kind = storage.InferKindFromID(lookup.ID)
		}
		if kind != "" {
			idx := traversal.NewGraphIndex()
			res, err := source.List(ctx, secCtx, storageCtx, storage.ListFilter{
				Kind:    kind,
				Filters: map[string]any{"id": lookup.ID},
			})
			if err == nil && res != nil {
				for _, obj := range res.Objects {
					if id, _ := obj["id"].(string); id == lookup.ID {
						traversal.AddQueryObject(idx, kind, obj)
					}
				}
			}
			return idx
		}
	}

	projectRoot := server.GetProjectRoot()
	if root, ok := server.storageProvider.(interface{ GetProjectRoot() string }); ok && root.GetProjectRoot() != "" {
		projectRoot = root.GetProjectRoot()
	}

	if len(kinds) > 0 {
		allKinds = kinds
	}
	return traversal.LoadPersistedQueryIndex(traversal.PersistedQueryIndexRequest{
		ProjectRoot: projectRoot,
		Source:      source,
		Context:     ctx,
		Security:    secCtx,
		Storage:     storageCtx,
		AllKinds:    allKinds,
		Kinds:       kinds,
	})
}
