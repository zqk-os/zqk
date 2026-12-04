package system

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	staleSpecsObjID       = "SPECS-BUILTIN-STALE"
	categorySpecFreshness = "specs"
	schedulerJobSpecFile  = "scheduler_job.yaml"
)

// checkBuiltinSpecsFreshness inspects project-local built-in specs for known required
// schema additions from the current binary (such as `cap_heartbeat` in scheduler_job.yaml)
// and emits a Tier-2 warning recommending `zqk system sync-specs` when stale (#1431).
//
// Projects without `.zqk/specs/objects/kernel/scheduler_job.yaml` return nil cleanly so
// minimal or partial test fixtures are unaffected.
func checkBuiltinSpecsFreshness(projectRoot string) []CheckResult {
	if projectRoot == emptyValue {
		return nil
	}

	specPath := filepath.Join(projectRoot, paths.ProcessInternalDir, "objects", "kernel", schedulerJobSpecFile)
	content, err := fileutil.ReadFile(specPath)
	if err != nil {
		return nil
	}

	if strings.Contains(string(content), scheduler.JobTypeCapHeartbeat) {
		return nil
	}

	syncCmd := paths.CLIInvocation("system sync-specs")
	onboardCmd := paths.CLIInvocation("system agent-onboard")
	relSpec := filepath.ToSlash(filepath.Join(paths.ProcessInternalDir, "objects", "kernel", schedulerJobSpecFile))
	msg := fmt.Sprintf(
		"STALE BUILT-IN SPECS: %s is missing built-in job_type %q required by this %s binary. "+
			"Run `%s` (or `%s`) to refresh project-local %s from this binary.",
		relSpec,
		scheduler.JobTypeCapHeartbeat,
		paths.CLICommandName,
		syncCmd,
		onboardCmd,
		paths.ProcessInternalDir,
	)

	return []CheckResult{
		{
			ObjectID:   staleSpecsObjID,
			ObjectKind: "system",
			FilePath:   specPath,
			Issues: []Issue{
				{
					Tier:        2,
					Category:    categorySpecFreshness,
					Message:     msg,
					AutoFixable: false,
					FixCommand:  syncCmd,
				},
			},
		},
	}
}

// appendBuiltinSpecsFreshnessResults appends a Tier-2 warning during workspace-wide
// `zqk system check` runs when project-local built-in specs are stale relative to the binary.
func appendBuiltinSpecsFreshnessResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	if projectRoot == emptyValue {
		return results
	}
	if cmd != nil {
		args := cmd.Flags().Args()
		isWorkspaceCheck := len(args) == 0 || (len(args) == 1 && args[0] == "all")
		if !isWorkspaceCheck {
			return results
		}
	}
	if specResults := checkBuiltinSpecsFreshness(projectRoot); len(specResults) > 0 {
		results = append(results, specResults...)
	}
	return results
}
