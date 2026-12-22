package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// RemediateHygieneFunc reaps stale locks and orphaned temp files inside projectRoot.
func RemediateHygieneFunc(_ context.Context, projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is empty")
	}
	opts := resourcehygiene.DefaultHygieneOptions()
	opts.ReapLocks = true
	opts.ReapTemp = true
	opts.ReapProcesses = false
	opts.EnforceRetention = false
	opts.ReapScorecards = false
	opts.ReapMetrics = false
	opts.DryRun = false

	res, err := resourcehygiene.ExecuteHygiene(projectRoot, opts)
	if err != nil {
		return "", err
	}
	if len(res.Errors) > 0 {
		return "", errfmt.Errorf("resource hygiene errors: %s", strings.Join(res.Errors, "; "))
	}
	return fmt.Sprintf("hygiene: reaped %d stale lock(s) and %d orphaned temp file(s)", res.LocksReaped, res.TempReaped), nil
}

// RemediateMigrateAuditorKeyFunc migrates an in-project auditor.priv key outside the project directory.
func RemediateMigrateAuditorKeyFunc(_ context.Context, projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is empty")
	}
	res, err := qa.MigrateAuditorPrivKey(qa.MigrateAuditorKeyOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("hygiene: %s (%s)", res.Status, res.Detail), nil
}

// RemediateAlignmentFunc refreshes the ambient alignment cache for projectRoot.
func RemediateAlignmentFunc(ctx context.Context, projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is empty")
	}
	store, err := storage.GetFileObjectStorage(projectRoot)
	if err != nil {
		return "", errfmt.Newf("open storage for alignment refresh").Wrap(err)
	}
	pulse, err := swarm.RunAlignmentPulse(concurrency.ContextOrBackground(ctx), projectRoot, store, pkgctx.NewSystemSecurityContext(), false)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("alignment: refreshed alignment cache (score %.1f%%)", pulse.AlignmentScore), nil
}

// RemediateDaemonsFunc recycles supervised project daemons onto the current binary.
func RemediateDaemonsFunc(ctx context.Context, projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("project root is empty")
	}
	res, err := overseer.RecycleProjectDaemons(concurrency.ContextOrBackground(ctx), overseer.RecycleOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("daemons: recycled project daemons (stopped %d, overseer_started=%t)", len(res.StoppedDaemons), res.OverseerStarted), nil
}
