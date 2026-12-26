package llm

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	hfadapter "github.com/zqk-os/zqk/pkg/adapters/huggingface"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newInspectCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmInspectCommandBuilder(), &cobra.Command{
		RunE: runLLMInspect,
	})
}

func newServeCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmServeCommandBuilder(), &cobra.Command{
		RunE: runLLMServe,
	})
	annotateModelTimeoutClass(cmd)
	return cmd
}

func newStatusCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmStatusCommandBuilder(), &cobra.Command{
		RunE: runLLMStatus,
	})
	annotateModelTimeoutClass(cmd)
	return cmd
}

func runLLMInspect(cmd *cobra.Command, args []string) error {
	format, err := process.CheckContextActivityAndFormat(cmd.Context(), cmd.Flags())
	if err != nil {
		return err
	}
	info, err := hfadapter.InspectCheckpoint(cmd.Context(), args[0], hfadapter.InspectOptions{})
	if err != nil {
		return errfmt.Newf("inspect checkpoint %q", args[0]).Wrap(err)
	}

	return renderLLMOutput(cmd.OutOrStdout(), format, info, func(buf *bytes.Buffer) {
		fmt.Fprintf(buf, "Target:          %s (%s)\n", info.Target, info.Source)
		fmt.Fprintf(buf, "Format:          %s\n", info.Format)
		if info.ModelType != "" {
			fmt.Fprintf(buf, "Model Type:      %s\n", info.ModelType)
		}
		if len(info.Architectures) > 0 {
			fmt.Fprintf(buf, "Architectures:   %s\n", strings.Join(info.Architectures, ", "))
		}
		if info.DType != "" {
			fmt.Fprintf(buf, "DType:           %s\n", info.DType)
		}
		if info.Quantization != "" {
			fmt.Fprintf(buf, "Quantization:    %s\n", info.Quantization)
		}
		fmt.Fprintf(buf, "Disk Size:       %s (%d bytes)\n", info.HumanSize, info.TotalBytes)
		fmt.Fprintf(buf, "Estimated VRAM:  %s\n", info.Memory.EstimatedVRAMHuman)
		fmt.Fprintf(buf, "Estimated RAM:   %s\n", info.Memory.EstimatedRAMHuman)
		fmt.Fprintf(buf, "Memory Formula:  %s\n", info.Memory.Formula)
		if info.Mount != nil && info.Mount.IsNetworkMount {
			fmt.Fprintf(buf, "Mount:           %s (network/FUSE at %s)\n", info.Mount.FSType, info.Mount.MountPoint)
		}
		if len(info.Warnings) > 0 {
			fmt.Fprintf(buf, "\nWarnings:\n")
			for _, w := range info.Warnings {
				fmt.Fprintf(buf, "  - %s\n", w)
			}
		}
		fmt.Fprintf(buf, "\nCompatible Local Runtimes:\n")
		fmt.Fprintf(buf, "%-26s %-10s %-6s %s\n", "RUNTIME", "STATUS", "PORT", "COMMAND / INSTALL")
		for _, rt := range info.Runtimes {
			st := "missing"
			action := rt.InstallHint
			if rt.Installed {
				st = "installed"
				action = rt.ServeCommand
			}
			if rt.Recommended {
				st += "*"
			}
			fmt.Fprintf(buf, "%-26s %-10s %-6d %s\n", rt.Name, st, rt.DefaultPort, action)
		}
	})
}

func runLLMServe(cmd *cobra.Command, args []string) error {
	if err := process.CheckContextActivity(cmd.Context()); err != nil {
		return err
	}

	var flags clipkg.FlagBag
	runtimeName := flags.String(cmd, "runtime")
	host := flags.String(cmd, "host")
	port := flags.Int(cmd, "port")
	start := flags.Bool(cmd, "start")
	register := flags.Bool(cmd, "register")
	projectRoot := flags.String(cmd, "project-root")
	timeout := flags.Duration(cmd, "timeout")
	format := flags.String(cmd, "format")
	if err := flags.Err(); err != nil {
		return err
	}

	if register && strings.TrimSpace(projectRoot) == "" {
		if cwd, err := fileutil.Getwd(); err == nil {
			projectRoot = cwd
		}
	}

	adapter := hfadapter.LocalServerAdapter{}
	res, serveErr := adapter.PrepareOrServe(cmd.Context(), args[0], hfadapter.LocalServeOptions{
		Runtime:         runtimeName,
		Host:            host,
		Port:            port,
		Start:           start,
		Register:        register,
		ProjectRoot:     projectRoot,
		ColdLoadTimeout: timeout,
	})
	if res == nil && serveErr != nil {
		return errfmt.Newf("prepare local server for %q", args[0]).Wrap(serveErr)
	}

	if err := renderLLMOutput(cmd.OutOrStdout(), format, res, func(buf *bytes.Buffer) {
		fmt.Fprintf(buf, "Target:            %s (%s)\n", res.Target, res.Format)
		fmt.Fprintf(buf, "Selected Runtime:  %s (installed=%v)\n", res.SelectedRuntime, res.Installed)
		fmt.Fprintf(buf, "Endpoint URL:      %s\n", res.BaseURL)
		fmt.Fprintf(buf, "Model ID:          %s\n", res.ModelID)
		switch {
		case res.AlreadyRunning:
			fmt.Fprintf(buf, "Server State:      already running\n")
		case res.Started:
			fmt.Fprintf(buf, "Server State:      started (pid=%d)\n", res.PID)
		case res.Installed:
			fmt.Fprintf(buf, "Start Command:     %s\n", res.Command)
		default:
			fmt.Fprintf(buf, "Install Runtime:   %s\n", res.InstallHint)
			fmt.Fprintf(buf, "Then Start With:   %s\n", res.Command)
		}
		if res.Registered && res.ConfigPath != "" {
			fmt.Fprintf(buf, "Config Updated:    %s\n", res.ConfigPath)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(buf, "Warning:           %s\n", w)
		}
	}); err != nil {
		return err
	}
	if serveErr != nil {
		return serveErr
	}
	return nil
}

func runLLMStatus(cmd *cobra.Command, args []string) error {
	return withLLMProbe(cmd, args, func(settings llmProbeSettings) error {
		cfg := settings.cfg
		format := settings.format
		noBenchmark := settings.noBenchmark
		probeCtx := settings.probeCtx
		status := hfadapter.ProbeEndpointStatus(probeCtx, cfg, hfadapter.StatusProbeOptions{
			SkipBenchmark: noBenchmark,
		})

		if err := renderLLMOutput(cmd.OutOrStdout(), format, status, func(buf *bytes.Buffer) {
			state := "NOT LISTENING"
			if status.Ready {
				state = "READY"
			} else if status.Listening {
				state = "LISTENING (NOT READY)"
			}
			fmt.Fprintf(buf, "%-16s %s\n", "STATUS:", state)
			fmt.Fprintf(buf, "%-16s %s\n", "PROVIDER:", status.Provider)
			fmt.Fprintf(buf, "%-16s %s\n", "ENDPOINT:", status.BaseURL)
			if status.ActiveModel != "" {
				fmt.Fprintf(buf, "%-16s %s\n", "MODEL:", status.ActiveModel)
			}
			if len(status.ServedModels) > 0 {
				fmt.Fprintf(buf, "%-16s %s\n", "SERVED MODELS:", strings.Join(status.ServedModels, ", "))
			}
			fmt.Fprintf(buf, "%-16s %dms\n", "LATENCY:", status.LatencyMs)
			fmt.Fprintf(buf, "%-16s %.2f tok/s\n", "SPEED:", status.TokensPerSec)
			fmt.Fprintf(buf, "%-16s %s\n", "BREAKER STATE:", status.BreakerState)
			if status.Message != "" {
				fmt.Fprintf(buf, "%-16s %s\n", "MESSAGE:", status.Message)
			}
		}); err != nil {
			return err
		}
		if !status.Ready {
			if status.Error != "" {
				return errfmt.Errorf("%s", status.Error)
			}
			return errfmt.Errorf("%s", status.Message)
		}
		return nil
	})
}
