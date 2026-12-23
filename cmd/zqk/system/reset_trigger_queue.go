package system

import (
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func NewResetTriggerQueueCmd() *cobra.Command {
	return clipkg.ApplyBuilder(clipkg.NewCommandBuilder("reset-trigger-queue").WithShort("Clear the scheduler trigger queue to prevent startup DDOS").Build(), &cobra.Command{
		Use:   "reset-trigger-queue",
		Short: "Clear the scheduler trigger queue to prevent startup DDOS",
		RunE: func(cmd *cobra.Command, args []string) error {
			projectRoot := strings.TrimSpace(ProjectRootOrResolve(""))
			if projectRoot == emptyValue {
				return errfmt.Errorf("could not resolve project root for reset-trigger-queue")
			}
			queueDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SchedulerSubdir, "triggers")
			err := fileutil.RemoveAll(queueDir)
			if err == nil {
				return cli.WriteOutput(cmd, []byte("Trigger queue cleared.\n"))
			}
			return err
		},
	})
}
