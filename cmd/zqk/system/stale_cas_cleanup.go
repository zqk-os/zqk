package system

import (
	"context"

	"github.com/zqk-os/zqk/pkg/logging"
	cleanupsvc "github.com/zqk-os/zqk/pkg/systemservice/cleanup"
)

// nilContext is a nil context retained for legacy package tests that verify nil-context guards.
var nilContext context.Context

// StaleCASCleanupResult holds the result of running Stale CAS cleanup for check results.
type StaleCASCleanupResult = cleanupsvc.StaleCASResult

// RunStaleCASCleanupForResults delegates stale CAS reconciliation to pkg/systemservice/cleanup.
func RunStaleCASCleanupForResults(projectRoot string, results []CheckResult, logger logging.Logger) StaleCASCleanupResult {
	return cleanupsvc.RunStaleCASForResults(projectRoot, results, logger, ClearCASDuplicateIDInventoryCache)
}
