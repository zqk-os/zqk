package cli

import (
	"context"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

// storageQueryContext aliases pkgctx.StorageContext so SemanticStorageDecorator satisfies storage.ObjectStorageProvider.
type storageQueryContext = pkgctx.StorageContext

// SemanticStorageDecorator wraps an ObjectStorageProvider to enforce
// Persona-Aware Context Filtering (Vocabulary Scheme Graph Traversal).
type SemanticStorageDecorator struct {
	storage.ObjectStorageProvider
}

// UnderlyingObjectStorageProvider returns the wrapped provider for file/CAS unwrap
// (state-restore WriteObjectRaw). TRACK
func (d *SemanticStorageDecorator) UnderlyingObjectStorageProvider() storage.ObjectStorageProvider {
	if d == nil {
		return nil
	}
	return d.ObjectStorageProvider
}

// isKindAllowed checks if the given kind is semantically allowed for the active vocabulary schemes.
func (d *SemanticStorageDecorator) isKindAllowed(ctx context.Context, secCtx *pkgctx.SecurityContext, kind string) bool {
	if secCtx == nil || len(secCtx.ActiveVocabularySchemes) == 0 {
		return true // No semantic filtering applied
	}

	// Always allow core structural and orchestrator objects to prevent breaking CLI functionality
	if kind == objects.KindStrategicPlan || kind == objects.KindPriorityPlan || kind == objects.KindPersona || kind == objects.KindVocabularyScheme || kind == objects.KindRole || kind == objects.KindAccount {
		return true
	}

	systemSecCtx := pkgctx.NewSystemSecurityContext()
	for _, vocabRef := range secCtx.ActiveVocabularySchemes {
		vocabObj, err := d.ObjectStorageProvider.Read(ctx, systemSecCtx, vocabRef)
		if err == nil {
			allowedAny, ok := vocabObj[objects.FieldKeyAllowedKinds].([]any)
			if ok {
				for _, a := range allowedAny {
					if aStr, okStr := a.(string); okStr && aStr == kind {
						return true
					}
				}
			} else if allowedStrs, ok2 := vocabObj[objects.FieldKeyAllowedKinds].([]string); ok2 {
				for _, aStr := range allowedStrs {
					if aStr == kind {
						return true
					}
				}
			}
		}
	}
	return false
}

func (d *SemanticStorageDecorator) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	obj, err := d.ObjectStorageProvider.Read(ctx, secCtx, id)
	if err != nil {
		return nil, err
	}
	kind, _ := obj[objects.FieldKeyKind].(string)
	if !d.isKindAllowed(ctx, secCtx, kind) {
		return nil, errfmt.Errorf("semantic filtering: object %s (kind: %s) is out of scope for active persona", id, kind)
	}
	return obj, nil
}

func (d *SemanticStorageDecorator) filterResult(ctx context.Context, secCtx *pkgctx.SecurityContext, res *storage.QueryResult, err error) (*storage.QueryResult, error) {
	if err != nil {
		return nil, err
	}
	d.filterSemanticObjects(ctx, secCtx, res)
	return res, nil
}

func (d *SemanticStorageDecorator) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *storageQueryContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	// If a specific kind is requested and it's not allowed, fast-fail
	if filter.Kind != "" && !d.isKindAllowed(ctx, secCtx, filter.Kind) {
		return &storage.QueryResult{Objects: []map[string]any{}}, nil
	}

	res, err := d.ObjectStorageProvider.List(ctx, secCtx, storageCtx, filter)
	return d.filterResult(ctx, secCtx, res, err)
}

func (d *SemanticStorageDecorator) Query(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *storageQueryContext, query storage.Query) (*storage.QueryResult, error) {
	res, err := d.ObjectStorageProvider.Query(ctx, secCtx, storageCtx, query)
	return d.filterResult(ctx, secCtx, res, err)
}

func (d *SemanticStorageDecorator) filterSemanticObjects(ctx context.Context, secCtx *pkgctx.SecurityContext, res *storage.QueryResult) {
	if res == nil || secCtx == nil || len(secCtx.ActiveVocabularySchemes) == 0 {
		return
	}
	var filtered []map[string]any
	for _, obj := range res.Objects {
		kind, _ := obj[objects.FieldKeyKind].(string)
		if d.isKindAllowed(ctx, secCtx, kind) {
			filtered = append(filtered, obj)
		}
	}
	res.Objects = filtered
}
