package system

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type objectPathResolver interface {
	GetFilePathForObject(id, kind string) (string, error)
}

// supplementalSystemCheckKinds returns high-volume work kinds that this check
// must load from storage. Full checks include all of them. A check aimed at one
// kind includes that kind only when it is one of those work kinds.
func supplementalSystemCheckKinds(checkCtx *AsyncCheckContext) []string {
	included := storagepkg.SystemCheckIncludedHighVolumeKinds()
	if checkCtx.TargetKind != emptyValue {
		if storagepkg.IsSystemCheckIncludedHighVolumeKind(checkCtx.TargetKind) {
			return []string{checkCtx.TargetKind}
		}
		return nil
	}
	if len(checkCtx.TargetIDs) > 0 {
		wanted := make(map[string]bool)
		for _, id := range checkCtx.TargetIDs {
			if kind := inferKindFromID(id); storagepkg.IsSystemCheckIncludedHighVolumeKind(kind) {
				wanted[kind] = true
			}
		}
		var kinds []string
		for _, kind := range included {
			if wanted[kind] {
				kinds = append(kinds, kind)
			}
		}
		return kinds
	}
	return included
}

func includeSupplementalDiscoveryKinds(kinds []string, supplemental []string) []string {
	for _, kind := range supplemental {
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func runtimeDeltaCurrentObjectPath(projectRoot, kind, id string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "runtime_delta_current", kind, id+".yaml")
}

// localStreamLocation rewrites a registry location that names another checkout
// so validation reads the stream segment inside this project.
func localStreamLocation(projectRoot, location string) string {
	marker := "/" + paths.ProjectDataDir + "/streams/"
	idx := strings.Index(filepath.ToSlash(location), marker)
	if idx < 0 {
		return location
	}
	return filepath.Join(projectRoot, filepath.FromSlash(filepath.ToSlash(location)[idx+1:]))
}

func resolveSupplementalObjectPath(projectRoot, kind, id string, provider storagepkg.ObjectStorageProvider) string {
	// Agent instructions listed by object list and queries come from the stream
	// record. The stream_current overlay can hold a different status.
	if kind == objects.KindAgentInstruction {
		if loc := storagepkg.StreamLocationFromPersistentRegistry(projectRoot, kind, id); loc != emptyValue {
			return localStreamLocation(projectRoot, loc)
		}
	}
	if resolver, ok := provider.(objectPathResolver); ok {
		if path, err := resolver.GetFilePathForObject(id, kind); err == nil && path != emptyValue {
			if !storagepkg.IsObjectDraftPlanePath(projectRoot, path) {
				return path
			}
			return emptyValue
		}
	}
	if kind == objects.KindSchedulerJob {
		overlay := runtimeDeltaCurrentObjectPath(projectRoot, kind, id)
		if _, err := fileutil.Stat(overlay); err == nil {
			return overlay
		}
	}
	return emptyValue
}

// discoverSupplementalSystemCheckObjects lists scheduler jobs, agent
// instructions, and verification matrices through storage, which is the same
// source object list and queries use.
func discoverSupplementalSystemCheckObjects(ctx context.Context, checkCtx *AsyncCheckContext, provider storagepkg.ObjectStorageProvider, kinds []string) []scannedFile {
	if provider == nil || len(kinds) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	targetSet := make(map[string]bool, len(checkCtx.TargetIDs))
	for _, id := range checkCtx.TargetIDs {
		targetSet[id] = true
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.NewStorageContext()
	var files []scannedFile
	seen := make(map[string]bool)
	for _, kind := range kinds {
		result, err := provider.List(ctx, secCtx, storageCtx, storagepkg.ListFilter{Kind: kind})
		if err != nil || result == nil {
			continue
		}
		for _, obj := range result.Objects {
			id, _ := obj[objects.FieldKeyID].(string)
			if id == emptyValue || seen[id] {
				continue
			}
			if len(targetSet) > 0 && !targetSet[id] {
				continue
			}
			path := resolveSupplementalObjectPath(checkCtx.ProjectRoot, kind, id, provider)
			if path == emptyValue {
				continue
			}
			seen[id] = true
			files = append(files, scannedFile{ObjectID: id, Kind: kind, Path: path})
		}
	}
	return files
}

func appendSupplementalDiscovery(ctx context.Context, in <-chan []scannedFile, extra []scannedFile) <-chan []scannedFile {
	if len(extra) == 0 {
		return in
	}
	out := make(chan []scannedFile, 1)
	goroutinelabels.NewGoroutine("system_check_supplemental_discovery", "adding scheduler jobs and agent instructions to system check discovery").
		WithContext(ctx).
		StartSimple(func() {
			defer close(out)
			for batch := range in {
				select {
				case out <- batch:
				case <-ctx.Done():
					return
				}
			}
			select {
			case out <- extra:
			case <-ctx.Done():
			}
		})
	return out
}
