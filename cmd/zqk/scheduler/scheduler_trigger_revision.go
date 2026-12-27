package scheduler

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// triggerDefinitionLine names the stored definition revision a trigger runs. The scheduler
// re-reads the job by ID before dispatch, so this is the revision executed unless the job is
// edited again before the run starts. Returns "" when the job cannot be read.
func triggerDefinitionLine(projectRoot, jobID string) string {
	if projectRoot == emptyValue || jobID == emptyValue || !fileutil.Exists(filepath.Join(projectRoot, paths.ProcessDir)) {
		return emptyValue
	}
	ctx, cancel := context.WithTimeout(pkgctx.NewSystemContext(), schedulerCoordinatorTimeout)
	defer cancel()
	provider, err := storagepkg.GetGlobalStorageProviderCache().GetOrCreate(ctx, projectRoot)
	if err != nil {
		logging.LogSwallowedError(err)
		return emptyValue
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	raw, err := provider.Read(ctx, secCtx, jobID)
	if err != nil || raw == nil {
		logging.LogSwallowedError(err)
		return emptyValue
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	job, err := schedulerpkg.NewJobLoader(provider, secCtx, logger, nil).HydrateJob(raw)
	if err != nil || job == nil {
		logging.LogSwallowedError(err)
		return emptyValue
	}
	return formatTriggerDefinitionLine(job)
}

func formatTriggerDefinitionLine(job *schedulerpkg.ScheduledJob) string {
	line := "Definition revision: " + job.DefinitionRevision()
	if !job.UpdatedAt.IsZero() {
		line += fmt.Sprintf(" (updated_at %s)", job.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return line + "\n"
}
