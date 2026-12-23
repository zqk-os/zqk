package system

import (
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
)

func NewRotateLogsCmd() *cobra.Command {
	return clipkg.ApplyBuilder(clipkg.NewCommandBuilder("rotate-logs").WithShort("Rotate and cleanup logs").Build(), &cobra.Command{
		Use:   "rotate-logs",
		Short: "Rotate and cleanup logs",
		RunE: func(cmd *cobra.Command, args []string) error {
			rotator := scheduler.NewLogRotator(filepath.Join(paths.ProjectDataDir, paths.LogsDir), logging.GetLoggerFromProfile("system"))
			err := rotator.Rotate(cmd.Context(), 7*24*time.Hour)
			if err == nil {
				return cli.WriteOutput(cmd, []byte("Logs rotated successfully\n"))
			}
			return err
		},
	})
}
