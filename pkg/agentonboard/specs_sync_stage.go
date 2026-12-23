package agentonboard

import (
	"fmt"

	"github.com/zqk-os/zqk/pkg/bootstrap"
)

func specsSyncStage(syncRes *bootstrap.SyncSpecsResult, dryRun bool) StageResult {
	detail := map[string]any{
		"dry_run":            dryRun,
		"updated_count":      0,
		"outdated_count":     0,
		"up_to_date_count":   0,
		"would_update_count": 0,
	}
	if syncRes != nil {
		detail["updated_count"] = syncRes.UpdatedCount
		detail["outdated_count"] = syncRes.OutdatedCount
		detail["up_to_date_count"] = syncRes.UpToDateCount
		detail["would_update_count"] = syncRes.WouldUpdateCount
		if dryRun {
			detail["note"] = fmt.Sprintf("apply would update %d built-in spec file(s), including tracked files", syncRes.WouldUpdateCount)
		} else {
			detail["note"] = fmt.Sprintf("updated %d built-in spec file(s), including tracked files", syncRes.UpdatedCount)
		}
	}
	return StageResult{Status: StageOK, Detail: detail}
}
