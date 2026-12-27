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
	"github.com/zqk-os/zqk/pkg/strutil"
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
		writeCheckpointInfoText(buf, info)
	})
}

func writeCheckpointInfoText(buf *bytes.Buffer, info *hfadapter.CheckpointInfo) {
	pairs := []strutil.KeyValue{
		{Key: "Target", Value: fmt.Sprintf("%s (%s)", info.Target, info.Source)},
		{Key: "Format", Value: fmt.Sprint(info.Format)},
	}
	pairs = appendNonEmpty(pairs, "Model Type", info.ModelType)
	if len(info.Architectures) > 0 {
		pairs = append(pairs, strutil.KeyValue{Key: "Architectures", Value: strings.Join(info.Architectures, ", ")})
	}
	pairs = appendNonEmpty(pairs, "DType", info.DType)
	pairs = appendNonEmpty(pairs, "Quantization", info.Quantization)
	pairs = append(pairs,
		strutil.KeyValue{Key: "Disk Size", Value: fmt.Sprintf("%s (%d bytes)", info.HumanSize, info.TotalBytes)},
		strutil.KeyValue{Key: "Estimated VRAM", Value: info.Memory.EstimatedVRAMHuman},
		strutil.KeyValue{Key: "Estimated RAM", Value: info.Memory.EstimatedRAMHuman},
		strutil.KeyValue{Key: "Memory Formula", Value: info.Memory.Formula},
	)
	if info.Mount != nil && info.Mount.IsNetworkMount {
		pairs = append(pairs, strutil.KeyValue{Key: "Mount", Value: fmt.Sprintf("%s (network/FUSE at %s)", info.Mount.FSType, info.Mount.MountPoint)})
	}
	buf.WriteString(llmKeyValues(pairs))
	if len(info.Warnings) > 0 {
		fmt.Fprintf(buf, "\nWarnings:\n")
		for _, w := range info.Warnings {
			fmt.Fprintf(buf, "  - %s\n", w)
		}
	}
	rows := make([][]string, len(info.Runtimes))
	for i, rt := range info.Runtimes {
		st := "missing"
		action := rt.InstallHint
		if rt.Installed {
			st = "installed"
			action = rt.ServeCommand
		}
		if rt.Recommended {
			st += "*"
		}
		rows[i] = []string{rt.Name, st, fmt.Sprint(rt.DefaultPort), action}
	}
	fmt.Fprintf(buf, "\nCompatible Local Runtimes:\n")
	buf.WriteString(strutil.Table{
		Headers:   runtimeTableHeaders,
		Rows:      rows,
		Separator: strutil.NarrowColumnSeparator,
		Widths:    runtimeTableWidths,
	}.String())
}

const llmKeyWidth = 16

var (
	runtimeTableHeaders = []string{"RUNTIME", "STATUS", "PORT", "COMMAND / INSTALL"}
	runtimeTableWidths  = []int{26, 10, 6}
)

func llmKeyValues(pairs []strutil.KeyValue) string {
	return strutil.KeyValueBlock{Pairs: pairs, KeySuffix: ":", KeyWidth: llmKeyWidth, Separator: strutil.NarrowColumnSeparator}.String()
}

func appendNonEmpty(pairs []strutil.KeyValue, key, value string) []strutil.KeyValue {
	if value == "" {
		return pairs
	}
	return append(pairs, strutil.KeyValue{Key: key, Value: value})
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
			writeEndpointStatusText(buf, status)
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

func writeEndpointStatusText(buf *bytes.Buffer, status *hfadapter.EndpointStatus) {
	state := "NOT LISTENING"
	if status.Ready {
		state = "READY"
	} else if status.Listening {
		state = "LISTENING (NOT READY)"
	}
	pairs := []strutil.KeyValue{
		{Key: "STATUS", Value: state},
		{Key: "PROVIDER", Value: status.Provider},
		{Key: "ENDPOINT", Value: status.BaseURL},
	}
	pairs = appendNonEmpty(pairs, "MODEL", status.ActiveModel)
	if len(status.ServedModels) > 0 {
		pairs = append(pairs, strutil.KeyValue{Key: "SERVED MODELS", Value: strings.Join(status.ServedModels, ", ")})
	}
	pairs = append(pairs,
		strutil.KeyValue{Key: "LATENCY", Value: fmt.Sprintf("%dms", status.LatencyMs)},
		strutil.KeyValue{Key: "SPEED", Value: fmt.Sprintf("%.2f tok/s", status.TokensPerSec)},
		strutil.KeyValue{Key: "BREAKER STATE", Value: status.BreakerState},
	)
	pairs = appendNonEmpty(pairs, "MESSAGE", status.Message)
	buf.WriteString(llmKeyValues(pairs))
}
