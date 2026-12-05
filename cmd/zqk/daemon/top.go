package daemon

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	daemonpkg "github.com/zqk-os/zqk/pkg/daemon"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
)

var (
	topProcessSampler daemonpkg.ProcessSampler = daemonpkg.DefaultProcessSampler
	topFDCounter      daemonpkg.FDCounter      = daemonpkg.DefaultFDCounter
	topNowFunc                                 = time.Now
)

func newTopCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonTopCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot, client, currentBin, target := resolveDaemonQueryContext(cmd, args)

		warnTestProcs, _ := cmd.Flags().GetInt("warn-test-procs")

		overseerRunning := client.IsRunning()
		lockRunning, overseerPID, _ := singleton.IsDaemonRunning(projectRoot, "overseer")
		if lockRunning && !overseerRunning {
			overseerRunning = true
		}

		var statuses []overseer.DaemonStatus
		if client.IsRunning() {
			ipcTarget := target
			if target == "overseer" {
				ipcTarget = ""
			}
			resp, err := sendOverseerAction(cmd.Context(), client, "status", ipcTarget)
			if err != nil {
				return err
			}
			statuses = resp.Daemons
		} else {
			reg, err := loadDaemonRegistry(projectRoot)
			if err != nil {
				return err
			}
			specs := reg.List()
			sort.Slice(specs, func(i, j int) bool {
				return specs[i].Name < specs[j].Name
			})
			for _, sp := range specs {
				if target != "" && sp.Name != target {
					continue
				}
				statuses = append(statuses, overseer.DaemonStatus{
					Name:         sp.Name,
					DesiredState: sp.DesiredState,
					ActualState:  overseer.ActualStateStopped,
				})
			}
			if target != "" && target != "overseer" && len(statuses) == 0 {
				return errfmt.Errorf("daemon %q not found in registry", target)
			}
		}

		targets := buildTopTargets(projectRoot, target, overseerRunning, overseerPID, statuses, currentBin)

		report, err := daemonpkg.CollectTopReport(cmd.Context(), targets, daemonpkg.TopOptions{
			OverseerRunning: overseerRunning,
			OverseerPID:     overseerPID,
			WarnTestProcs:   warnTestProcs,
			Sampler:         topProcessSampler,
			FDCounter:       topFDCounter,
			Now:             topNowFunc,
		})
		if err != nil {
			return err
		}

		if cli.GetFormat(cmd) == cli.FormatTable {
			return cli.WriteOutput(cmd, []byte(renderTopTable(report)))
		}
		return cli.FormatOutput(cmd, report)
	}
	cli.AddCommonFlags(cmd)
	return cmd
}

func buildTopTargets(
	projectRoot string,
	targetFilter string,
	overseerRunning bool,
	overseerPID int,
	statuses []overseer.DaemonStatus,
	currentBin overseer.BinaryFingerprint,
) []daemonpkg.DaemonTarget {
	var targets []daemonpkg.DaemonTarget

	if targetFilter == "" || targetFilter == "overseer" {
		if overseerPID > 0 {
			startedAt := overseer.ReadLockStartedAt(projectRoot, "overseer")
			stale := overseer.IsBinaryStale(overseer.BinaryFingerprint{}, startedAt, currentBin)
			targets = append(targets, daemonpkg.DaemonTarget{
				Name:        "overseer",
				PID:         overseerPID,
				State:       string(overseer.ActualStateRunning),
				Supervised:  true,
				StaleBinary: stale,
			})
		} else if targetFilter == "overseer" {
			state := string(overseer.ActualStateStopped)
			if overseerRunning {
				state = string(overseer.ActualStateRunning)
			}
			targets = append(targets, daemonpkg.DaemonTarget{
				Name:       "overseer",
				PID:        0,
				State:      state,
				Supervised: overseerRunning,
			})
		}
	}

	if targetFilter == "overseer" {
		return targets
	}

	for i := range statuses {
		overseer.EnrichDaemonStatus(projectRoot, &statuses[i], currentBin)
		targets = append(targets, daemonpkg.DaemonTarget{
			Name:        statuses[i].Name,
			PID:         statuses[i].PID,
			State:       string(statuses[i].ActualState),
			Supervised:  statuses[i].Supervised,
			StaleBinary: statuses[i].StaleBinary,
		})
	}
	return targets
}

func renderTopTable(report *daemonpkg.TopReport) string {
	var out bytes.Buffer

	if report.OverseerRunning {
		if report.OverseerPID > 0 {
			fmt.Fprintf(&out, "Overseer: running (PID %d)\n", report.OverseerPID)
		} else {
			fmt.Fprintf(&out, "Overseer: running\n")
		}
	} else {
		fmt.Fprintf(&out, "Overseer: stopped\n")
	}

	var twBuf bytes.Buffer
	tw := tabwriter.NewWriter(&twBuf, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "DAEMON\tPID\tSTATE\tCPU%\tRSS(MB)\tFDS\tCHILDREN\tSTALE")

	if len(report.Daemons) == 0 {
		fmt.Fprintln(tw, "(none)\t-\t-\t-\t-\t-\t-\t-")
	} else {
		for _, d := range report.Daemons {
			pidStr := "-"
			cpuStr := "-"
			rssStr := "-"
			fdStr := "-"
			childStr := "-"
			if d.PID > 0 {
				pidStr = strconv.Itoa(d.PID)
				cpuStr = fmt.Sprintf("%.1f", d.CPUPercent)
				rssStr = fmt.Sprintf("%.1f", d.RSSMB)
				if d.OpenFDs < 0 {
					fdStr = "n/a"
				} else {
					fdStr = strconv.Itoa(d.OpenFDs)
				}
				childStr = formatChildPIDs(d.ChildPIDs)
			}
			staleStr := "no"
			if d.StaleBinary {
				staleStr = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				d.Name, pidStr, d.State, cpuStr, rssStr, fdStr, childStr, staleStr)
		}
	}

	_ = tw.Flush()
	out.WriteString(twBuf.String())

	fmt.Fprintf(&out, "Totals: %d running | %.1f%% CPU | %.1f MB RSS | %d FDs | %d child PIDs\n",
		report.Totals.RunningDaemons,
		report.Totals.TotalCPUPercent,
		report.Totals.TotalRSSMB,
		report.Totals.TotalOpenFDs,
		report.Totals.TotalChildPIDs,
	)

	tp := report.TestPressure
	fmt.Fprintf(&out, "Host .test Pressure: %s | %d active .test procs | %.1f MB RSS (warn >= %d, critical >= %d)\n",
		strings.ToUpper(tp.PressureLevel),
		tp.TestProcessCount,
		tp.TestProcessRSSMB,
		tp.WarnThreshold,
		tp.CriticalThreshold,
	)

	if report.Totals.StaleBinaryCount > 0 {
		fmt.Fprintf(&out, "Hint: %d daemon(s) running on a stale binary. Run '%s' to upgrade.\n",
			report.Totals.StaleBinaryCount,
			paths.CLIUsage("daemon", "recycle"),
		)
	}

	return out.String()
}

func formatChildPIDs(pids []int) string {
	if len(pids) == 0 {
		return "0"
	}
	parts := make([]string, 0, len(pids))
	for i, pid := range pids {
		if i >= 4 {
			parts = append(parts, fmt.Sprintf("+%d", len(pids)-i))
			break
		}
		parts = append(parts, strconv.Itoa(pid))
	}
	return fmt.Sprintf("%d [%s]", len(pids), strings.Join(parts, ","))
}
