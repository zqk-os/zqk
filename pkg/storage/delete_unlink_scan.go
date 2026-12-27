package storage

import (
	"context"
	"slices"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

// unlinkInboundReferencesBeforeDelete strips id from every object that references it and
// returns the referrers that still block the delete. Referrers come from the object data as
// well as the reverse-reference index, because the index can be missing, rejected as bound
// to another project root (a copied kernel), or ready but missing edges.
func (f *FileObjectStorage) unlinkInboundReferencesBeforeDelete(ctx context.Context, secCtx *pkgctx.SecurityContext, id, kind string, indexed []string) ([]string, error) {
	scanned, err := f.inboundReferrersFromObjectData(ctx, secCtx, id)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgCheckDeps).Wrap(err)
	}
	dependents := filterBlockingDependents(mergeDependentIDs(indexed, scanned))
	if len(dependents) == 0 {
		return dependents, nil
	}
	if err := UnlinkReferencesFromDependents(ctx, secCtx, f, id, dependents); err != nil {
		return nil, errfmt.Newf(ErrMsgUnlinkRefsFail).Wrap(err)
	}
	if f.projectRoot != emptyValue {
		if err := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(f.projectRoot, IndexFlushAfterCreateTimeout); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).Error(ErrMsgSwallowedError, err).Log()
		}
	}
	remaining, err := f.findDependents(ctx, id, kind)
	if err != nil {
		return nil, errfmt.Newf(ErrMsgCheckDepsAfterUnlink).Wrap(err)
	}
	return filterBlockingDependents(remaining), nil
}

// inboundReferrersFromObjectData lists objects whose reference fields hold targetID, read from
// stored object data (CAS and draft plane) rather than from the reverse-reference index.
func (f *FileObjectStorage) inboundReferrersFromObjectData(ctx context.Context, secCtx *pkgctx.SecurityContext, targetID string) ([]string, error) {
	seen := map[string]struct{}{targetID: {}}
	var out []string
	for _, kind := range objects.GetGlobalKindMapper().GetAllKinds() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isExcludedReverseRefKind(f.projectRoot, kind) {
			continue
		}
		res, err := f.List(ctx, secCtx, pkgctx.GetStorageContext(), ListFilter{Kind: kind})
		if err != nil && !IsExpectedMissingErr(err) {
			return nil, errfmt.Errorf(ConstMiscScanReferrersOfKindSW, kind, err)
		}
		if res != nil {
			out = appendReferrersOfID(res.Objects, targetID, seen, out)
		}
		out = appendDraftPlaneDependentsForKind(f, targetID, kind, seen, out, nil)
	}
	return out, nil
}

func appendReferrersOfID(objs []map[string]any, targetID string, seen map[string]struct{}, out []string) []string {
	for _, obj := range objs {
		oid := objects.GetString(obj, objects.FieldKeyID)
		if oid == emptyValue {
			continue
		}
		if _, ok := seen[oid]; ok {
			continue
		}
		if StripReferenceFieldsRemovingID(obj, targetID) != nil {
			seen[oid] = struct{}{}
			out = append(out, oid)
		}
	}
	return out
}

func mergeDependentIDs(a, b []string) []string {
	out := slices.Clone(a)
	for _, id := range b {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
