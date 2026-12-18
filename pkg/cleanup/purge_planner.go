// SPDX-License-Identifier: Apache-2.0
package cleanup

import (
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	errNilPurgePlanner     = "cleanup: purge planner is nil"
	errNilVendorCatalog    = "cleanup: vendor path catalog is nil"
	errNeverUnlinkFmt      = "cleanup: refusing to purge never-unlink path: %s"
	errScrubInPlaceWipeFmt = "cleanup: refusing to unlink scrub-in-place path: %s"
	errPathNotInCatalogFmt = "cleanup: path not in vendor catalog: %s"
)

// PurgePlan is a wipe plan containing only disposable targets.
type PurgePlan struct {
	Targets []string
}

// PurgePlanner builds wipe plans and fail-closes on protected paths.
type PurgePlanner struct {
	catalog *VendorPathCatalog
}

// NewPurgePlanner returns a planner bound to the given vendor path catalog.
func NewPurgePlanner(catalog *VendorPathCatalog) *PurgePlanner {
	return &PurgePlanner{catalog: catalog}
}

// PlanWipe accepts only disposable catalog paths. Never-unlink and scrub-in-place
// candidates are rejected; mixed batches fail closed.
func (p *PurgePlanner) PlanWipe(candidates []string) (*PurgePlan, error) {
	if p == nil {
		return nil, errfmt.Errorf(errNilPurgePlanner)
	}
	if p.catalog == nil {
		return nil, errfmt.Errorf(errNilVendorCatalog)
	}
	plan := &PurgePlan{Targets: make([]string, 0, len(candidates))}
	for _, raw := range candidates {
		path := filepath.Clean(raw)
		class, ok := p.catalog.Classify(path)
		if !ok {
			return nil, errfmt.Errorf(errPathNotInCatalogFmt, path)
		}
		switch class {
		case PathClassNeverUnlink:
			return nil, errfmt.Errorf(errNeverUnlinkFmt, path)
		case PathClassScrubInPlace:
			return nil, errfmt.Errorf(errScrubInPlaceWipeFmt, path)
		case PathClassDisposable:
			plan.Targets = append(plan.Targets, path)
		default:
			return nil, errfmt.Errorf(errPathNotInCatalogFmt, path)
		}
	}
	return plan, nil
}
