package system

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cli/ux"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/diskusage"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
)

// NewDiskMaintenanceCmd trims build caches, stale scratch and ended agent
// worktrees when free space is low.
// Spec: .zqk/cli/specs/system/disk_maintenance_command.yaml
func NewDiskMaintenanceCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemDiskMaintenanceCommandBuilder()
	cmd.RunE = runDiskMaintenance
	return cmd
}

func runDiskMaintenance(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		root := proc.ProjectRoot()
		if root == "" {
			return errfmt.Errorf("project root required")
		}
		only, err := diskmaint.ParseOnly(flagutil.StringSlice(cmd, "only"))
		if err != nil {
			return err
		}
		cfg, err := diskmaint.LoadConfig(root)
		if err != nil {
			return errfmt.Newf("load maintenance.disk config").Wrap(err)
		}
		outFmt, structured := parseStructuredOutputFormat(flagutil.String(cmd, "format"))
		opts := diskmaint.Options{
			ProjectRoot: root, Config: cfg, Only: only,
			DryRun:          flagutil.Bool(cmd, "dry-run"),
			IgnoreThreshold: flagutil.Bool(cmd, "ignore-threshold"),
			TaskStatus:      diskmaint.StorageTaskStatus(proc.Storage(), proc.ResolvedSecurityContext()),
		}
		var tracker *ux.StepTracker
		if !structured {
			tracker = ux.NewStepTracker("Disk maintenance")
			opts.Progress = func(category string) { tracker.Update(category) }
		}
		rep, err := diskmaint.Run(cli.CommandContext(cmd), opts)
		if err != nil {
			tracker.Fail("Disk maintenance failed", err)
			return errfmt.Newf("disk maintenance").Wrap(err)
		}
		if structured {
			if fmtErr := cli.FormatOutputAs(cmd, outFmt, map[string]any{objects.FieldKeyStatus: diskMaintenanceStatus(rep), "report": rep}); fmtErr != nil {
				return fmtErr
			}
			return rep.Err()
		}
		tracker.Complete("Disk maintenance finished")
		renderDiskMaintenance(cmd.OutOrStdout(), rep, flagutil.Bool(cmd, "verbose-skips"))
		return rep.Err()
	})(cmd, args)
}

func diskMaintenanceStatus(rep *diskmaint.Report) string {
	switch {
	case rep.StillLow:
		return "low_space"
	case rep.Interrupted != "":
		return "interrupted"
	}
	return objects.ObjectStatusSuccess
}

func renderDiskMaintenance(w io.Writer, rep *diskmaint.Report, verboseSkips bool) {
	var b strings.Builder
	mode := "run"
	if rep.DryRun {
		mode = "dry run, nothing removed"
	}
	fmt.Fprintf(&b, "Disk maintenance (%s)\n", mode)
	fmt.Fprintf(&b, "Volume %s: %s free of %s; threshold %s\n", rep.VolumePath,
		diskusage.FormatBytes(rep.FreeBefore), diskusage.FormatBytes(rep.TotalBytes), diskusage.FormatBytes(rep.ThresholdBytes))
	for _, warning := range rep.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", warning)
	}
	if rep.Limits == nil {
		b.WriteString("Free space is above the threshold; nothing to do (--ignore-threshold runs the mildest level).\n")
		writeDiskMaintenanceOutput(w, b.String())
		return
	}
	fmt.Fprintf(&b, "Level %d: cache entries unused for %s, scratch older than %s\n",
		rep.Level, rep.Limits.CacheMaxAge, rep.Limits.ScratchMaxAge)
	for _, c := range rep.Categories {
		renderDiskMaintenanceCategory(&b, c, verboseSkips)
	}
	verb, after := "Reclaimed", "free now"
	if rep.DryRun {
		verb, after = "Would reclaim", "free after"
	}
	fmt.Fprintf(&b, "\n%s %s; %s %s\n", verb, diskusage.FormatBytes(rep.ReclaimedBytes), after, diskusage.FormatBytes(rep.FreeAfter))
	if rep.LogPath != "" {
		fmt.Fprintf(&b, "Removal log: %s\n", rep.LogPath)
	}
	if rep.Interrupted != "" {
		fmt.Fprintf(&b, "Interrupted (%s) before every category finished; anything not yet checked was kept. Rerun with a longer --timeout\n", rep.Interrupted)
	}
	if rep.Alert != "" {
		fmt.Fprintf(&b, "%s\n", rep.Alert)
	}
	writeDiskMaintenanceOutput(w, b.String())
}

func renderDiskMaintenanceCategory(b *strings.Builder, c diskmaint.CategoryResult, verboseSkips bool) {
	fmt.Fprintf(b, "\n%s %s\n", c.Category, c.Target)
	switch {
	case c.Error != "":
		fmt.Fprintf(b, "  error: %s\n", c.Error)
	case c.Note != "":
		fmt.Fprintf(b, "  %s\n", c.Note)
	}
	fmt.Fprintf(b, "  %d removable, %s", c.Entries, diskusage.FormatBytes(c.Bytes))
	if c.Kept > 0 {
		fmt.Fprintf(b, "; %d recent kept", c.Kept)
	}
	if c.Failures > 0 {
		fmt.Fprintf(b, "; %d failures", c.Failures)
	}
	b.WriteString("\n")
	for _, rm := range c.Removals {
		fmt.Fprintf(b, "  - %s (%s)", rm.Path, diskusage.FormatBytes(rm.Bytes))
		if rm.Task != "" {
			fmt.Fprintf(b, " task %s, branch %s", rm.Task, rm.Branch)
		}
		b.WriteString("\n")
	}
	if verboseSkips {
		for _, s := range c.Skipped {
			fmt.Fprintf(b, "  kept %s: %s %s\n", s.Path, s.Reason, s.Detail)
		}
		return
	}
	if summary := summarizeSkips(c.Skipped); summary != "" {
		fmt.Fprintf(b, "  kept: %s\n", summary)
	}
}

func summarizeSkips(skips []diskmaint.Skip) string {
	counts := map[string]int{}
	for _, s := range skips {
		counts[s.Reason]++
	}
	reasons := make([]string, 0, len(counts))
	for r := range counts {
		reasons = append(reasons, r)
	}
	sort.Strings(reasons)
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = fmt.Sprintf("%s %d", r, counts[r])
	}
	return strings.Join(parts, ", ")
}

func writeDiskMaintenanceOutput(w io.Writer, s string) {
	if _, err := io.WriteString(w, s); err != nil {
		logging.LogSwallowedError(err)
	}
}
