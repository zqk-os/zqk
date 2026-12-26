package query

import (
	"context"

	clipkg "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// loadQueryIndex prepares the graph index for one query. A lookup of one
// object by ID reads only that object. Other queries reuse the query index
// saved on disk and rebuild it from storage when it is stale or invalid.
func loadQueryIndex(ctx context.Context, proc *clipkg.Processor, ast *traversal.QueryAST, targetKinds []string) *traversal.GraphIndex {
	if proc == nil || proc.Storage() == nil {
		return traversal.NewGraphIndex()
	}
	if lookup, ok := traversal.SingleIDLookup(ast); ok {
		if idx, loaded := loadIDLookupIndex(ctx, proc, lookup); loaded {
			return idx
		}
	}
	// A labeled query only needs the kinds named in its patterns, so its saved
	// index contains those kinds. An unlabeled query needs every kind.
	allKinds := targetKinds
	if len(allKinds) == 0 {
		allKinds = allQueryIndexKinds()
	}
	return traversal.LoadPersistedQueryIndex(traversal.PersistedQueryIndexRequest{
		ProjectRoot: proc.ResolvedProjectRoot(),
		Source:      proc.Storage(),
		Context:     proc.OperationContext(),
		Security:    proc.SecurityContext(),
		Storage:     proc.StorageContext(),
		AllKinds:    allKinds,
		Kinds:       targetKinds,
	})
}

// loadIDLookupIndex reads the single object named by an ID lookup through the
// list path, which applies the same permission, draft-plane, and visibility
// rules as listing the whole kind.
func loadIDLookupIndex(ctx context.Context, proc *clipkg.Processor, lookup traversal.IDLookup) (*traversal.GraphIndex, bool) {
	kind := lookup.Kind
	if kind == "" {
		kind = storage.InferKindFromID(lookup.ID)
	}
	if kind == "" {
		return nil, false
	}
	opCtx := proc.OperationContext()
	if opCtx == nil {
		opCtx = ctx
	}
	if opCtx == nil {
		opCtx = context.Background()
	}
	res, err := proc.Storage().List(opCtx, proc.SecurityContext(), proc.StorageContext(), storage.ListFilter{
		Kind:    kind,
		Filters: map[string]any{objects.FieldKeyID: lookup.ID},
	})
	idx := traversal.NewGraphIndex()
	if err != nil || res == nil {
		return idx, true
	}
	for _, obj := range res.Objects {
		if id, _ := obj[objects.FieldKeyID].(string); id == lookup.ID {
			traversal.AddQueryObject(idx, kind, obj)
		}
	}
	return idx, true
}

func allQueryIndexKinds() []string {
	registry := objects.GetGlobalFieldRegistry()
	loadErr := registry.LoadFields()
	kinds, err := registry.GetAllKinds()
	if (loadErr != nil && len(kinds) == 0) || err != nil || len(kinds) == 0 {
		return append([]string(nil), defaultQueryKinds...)
	}
	return kinds
}
