package testdiscovery

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/strutil"
)

// ImpactedRunOptions configures diff-scoped impacted test planning/execution.
type ImpactedRunOptions struct {
	ProjectRoot  string
	DiffRef      string
	ChangedFiles []string
	DryRun       bool
	Force        bool
	CachePath    string
}

// ImpactedRunPlan is the resolved execution plan for `zqk test impacted`.
type ImpactedRunPlan struct {
	DiffRef          string
	ChangedFiles     []string
	SeedPackages     []string
	ImpactedPackages []string
	ToRun            []string
	SkippedCached    []string
	PackageHashes    map[string]string
	ExpandedFailOpen bool
	FailOpenReason   string
	DryRun           bool
	Force            bool
}

// normalizePackageID strips go-test ./ prefixes for receipt hashing and cache keys.
// The fail-open sentinel "./..." is preserved.
func normalizePackageID(packageID string) string {
	pkg := filepath.ToSlash(strings.TrimSpace(packageID))
	if pkg == DefaultFailOpenPackage || pkg == "..." {
		return DefaultFailOpenPackage
	}
	pkg = strings.TrimPrefix(pkg, "./")
	return pkg
}

// ListChangedFilesSinceDiff returns repo-relative paths changed between DiffRef and the
// working tree via git. Prefer ChangedFilesFromDiff for new call sites.
func ListChangedFilesSinceDiff(projectRoot, diffRef string) ([]string, error) {
	if err := strutil.ErrorOnBlank(diffRef, "diff ref"); err != nil {
		return nil, errfmt.Newf("diff ref is required for impacted selection").Wrap(err)
	}
	return ChangedFilesFromDiff(context.Background(), projectRoot, diffRef)
}

// PlanImpactedRun resolves changed files, transitive impacted test packages, and
// content-addressed receipt skips for a `--diff` invocation.
func PlanImpactedRun(ctx context.Context, opts ImpactedRunOptions) (*ImpactedRunPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := resolveImpactRoot(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.DiffRef) == "" && len(opts.ChangedFiles) == 0 {
		return nil, errfmt.Errorf("diff ref or changed files are required")
	}

	impact, err := DefaultImpactResolver.Resolve(ctx, ImpactRequest{
		ProjectRoot:  root,
		DiffRef:      opts.DiffRef,
		ChangedFiles: opts.ChangedFiles,
	})
	if err != nil {
		return nil, err
	}

	impacted := make([]string, 0, len(impact.Packages))
	for _, pkg := range impact.Packages {
		if id := normalizePackageID(pkg); id != "" {
			impacted = append(impacted, id)
		}
	}
	if len(impacted) == 0 {
		for _, pkg := range impact.ImpactedPackages {
			if id := normalizePackageID(pkg); id != "" {
				impacted = append(impacted, id)
			}
		}
	}

	cachePath := strings.TrimSpace(opts.CachePath)
	if cachePath == "" {
		cachePath = DefaultPassReceiptCachePath(root)
	}
	cache := LoadPassReceiptCache(cachePath)

	selection, err := SelectPackagesToRun(root, impacted, cache, opts.Force)
	if err != nil {
		return nil, err
	}

	seeds := make([]string, 0, len(impact.SeedPackages))
	for _, pkg := range impact.SeedPackages {
		if id := normalizePackageID(pkg); id != "" {
			seeds = append(seeds, id)
		}
	}

	return &ImpactedRunPlan{
		DiffRef:          opts.DiffRef,
		ChangedFiles:     append([]string{}, impact.ChangedFiles...),
		SeedPackages:     seeds,
		ImpactedPackages: impacted,
		ToRun:            append([]string{}, selection.ToRun...),
		SkippedCached:    append([]string{}, selection.SkippedCached...),
		PackageHashes:    selection.PackageHashes,
		ExpandedFailOpen: impact.ExpandedFailOpen || impact.FailOpen,
		FailOpenReason:   firstNonEmpty(impact.FailOpenReason, impact.Reason),
		DryRun:           opts.DryRun,
		Force:            opts.Force,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
