package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	hfadapter "github.com/zqk-os/zqk/pkg/adapters/huggingface"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/configsync"
	"github.com/zqk-os/zqk/pkg/errfmt"
	llmpkg "github.com/zqk-os/zqk/pkg/llm"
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
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[configsync.AnnotationTimeoutClass] = "model"
	return cmd
}

func newStatusCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmStatusCommandBuilder(), &cobra.Command{
		RunE: runLLMStatus,
	})
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[configsync.AnnotationTimeoutClass] = "model"
	return cmd
}

func runLLMInspect(cmd *cobra.Command, args []string) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	process.TouchMeaningfulActivity()

	format, _ := cmd.Flags().GetString("format")
	info, err := hfadapter.InspectCheckpoint(cmd.Context(), args[0], hfadapter.InspectOptions{})
	if err != nil {
		return errfmt.Newf("inspect checkpoint %q", args[0]).Wrap(err)
	}

	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "text":
		fmt.Fprintf(&buf, "Target:          %s (%s)\n", info.Target, info.Source)
		fmt.Fprintf(&buf, "Format:          %s\n", info.Format)
		if info.ModelType != "" {
			fmt.Fprintf(&buf, "Model Type:      %s\n", info.ModelType)
		}
		if len(info.Architectures) > 0 {
			fmt.Fprintf(&buf, "Architectures:   %s\n", strings.Join(info.Architectures, ", "))
		}
		if info.DType != "" {
			fmt.Fprintf(&buf, "DType:           %s\n", info.DType)
		}
		if info.Quantization != "" {
			fmt.Fprintf(&buf, "Quantization:    %s\n", info.Quantization)
		}
		fmt.Fprintf(&buf, "Disk Size:       %s (%d bytes)\n", info.HumanSize, info.TotalBytes)
		fmt.Fprintf(&buf, "Estimated VRAM:  %s\n", info.Memory.EstimatedVRAMHuman)
		fmt.Fprintf(&buf, "Estimated RAM:   %s\n", info.Memory.EstimatedRAMHuman)
		fmt.Fprintf(&buf, "Memory Formula:  %s\n", info.Memory.Formula)
		if info.Mount != nil && info.Mount.IsNetworkMount {
			fmt.Fprintf(&buf, "Mount:           %s (network/FUSE at %s)\n", info.Mount.FSType, info.Mount.MountPoint)
		}
		if len(info.Warnings) > 0 {
			fmt.Fprintf(&buf, "\nWarnings:\n")
			for _, w := range info.Warnings {
				fmt.Fprintf(&buf, "  - %s\n", w)
			}
		}
		fmt.Fprintf(&buf, "\nCompatible Local Runtimes:\n")
		fmt.Fprintf(&buf, "%-26s %-10s %-6s %s\n", "RUNTIME", "STATUS", "PORT", "COMMAND / INSTALL")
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
			fmt.Fprintf(&buf, "%-26s %-10s %-6d %s\n", rt.Name, st, rt.DefaultPort, action)
		}
	case "json":
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			return err
		}
	case "yaml", "yml":
		data, err := yaml.Marshal(info)
		if err != nil {
			return err
		}
		buf.Write(data)
	default:
		return errfmt.Errorf("unsupported format %q: supported formats are table, text, json, yaml", format)
	}

	_, err = cmd.OutOrStdout().Write(buf.Bytes())
	return err
}

func runLLMServe(cmd *cobra.Command, args []string) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	process.TouchMeaningfulActivity()

	runtimeName, _ := cmd.Flags().GetString("runtime")
	host, _ := cmd.Flags().GetString("host")
	port, _ := cmd.Flags().GetInt("port")
	start, _ := cmd.Flags().GetBool("start")
	register, _ := cmd.Flags().GetBool("register")
	projectRoot, _ := cmd.Flags().GetString("project-root")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	format, _ := cmd.Flags().GetString("format")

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

	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "table":
		fmt.Fprintf(&buf, "Target:            %s (%s)\n", res.Target, res.Format)
		fmt.Fprintf(&buf, "Selected Runtime:  %s (installed=%v)\n", res.SelectedRuntime, res.Installed)
		fmt.Fprintf(&buf, "Endpoint URL:      %s\n", res.BaseURL)
		fmt.Fprintf(&buf, "Model ID:          %s\n", res.ModelID)
		if res.AlreadyRunning {
			fmt.Fprintf(&buf, "Server State:      already running\n")
		} else if res.Started {
			fmt.Fprintf(&buf, "Server State:      started (pid=%d)\n", res.PID)
		} else if res.Installed {
			fmt.Fprintf(&buf, "Start Command:     %s\n", res.Command)
		} else {
			fmt.Fprintf(&buf, "Install Runtime:   %s\n", res.InstallHint)
			fmt.Fprintf(&buf, "Then Start With:   %s\n", res.Command)
		}
		if res.Registered && res.ConfigPath != "" {
			fmt.Fprintf(&buf, "Config Updated:    %s\n", res.ConfigPath)
		}
		for _, w := range res.Warnings {
			fmt.Fprintf(&buf, "Warning:           %s\n", w)
		}
	case "json":
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	case "yaml", "yml":
		data, err := yaml.Marshal(res)
		if err != nil {
			return err
		}
		buf.Write(data)
	default:
		return errfmt.Errorf("unsupported format %q: supported formats are text, table, json, yaml", format)
	}

	_, _ = cmd.OutOrStdout().Write(buf.Bytes())
	if serveErr != nil {
		return serveErr
	}
	return nil
}

func runLLMStatus(cmd *cobra.Command, args []string) error {
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	process.TouchMeaningfulActivity()

	modelOverride, _ := cmd.Flags().GetString("model")
	baseURLOverride, _ := cmd.Flags().GetString("base-url")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	noBenchmark, _ := cmd.Flags().GetBool("no-benchmark")
	format, _ := cmd.Flags().GetString("format")

	cfg := llmpkg.DefaultConfig(cmd.Context())
	if len(args) > 0 {
		target := strings.ToLower(strings.TrimSpace(args[0]))
		preset, ok := llmpkg.LookupOpenWeightPreset(llmpkg.ProviderEngineType(target))
		if !ok {
			return errfmt.Errorf("unknown provider profile %q; run `zqk llm list` to inspect shipped profiles", target)
		}
		cfg = &llmpkg.Config{
			Provider:          string(preset.EngineType),
			BaseURL:           preset.BaseURL,
			ChatModel:         preset.DefaultModel,
			ContextWindowSize: preset.MaxContextTokens,
			Timeout:           timeout,
		}
		if preset.AuthEnvVar != "" {
			cfg.APIKey = strings.TrimSpace(os.Getenv(preset.AuthEnvVar))
		}
		llmpkg.ApplyProviderAdapters(cfg)
	}

	if strings.TrimSpace(baseURLOverride) != "" {
		cfg.BaseURL = strings.TrimSpace(baseURLOverride)
	}
	if strings.TrimSpace(modelOverride) != "" {
		cfg.ChatModel = strings.TrimSpace(modelOverride)
	}
	if timeout > 0 {
		cfg.ApplyTimeoutOverride(timeout, llmpkg.TimeoutSourceFlag)
	}

	probeCtx := cmd.Context()
	var cancel context.CancelFunc
	if cfg.Timeout > 0 {
		probeCtx, cancel = context.WithTimeout(probeCtx, cfg.Timeout)
		defer cancel()
	}

	status := hfadapter.ProbeEndpointStatus(probeCtx, cfg, hfadapter.StatusProbeOptions{
		SkipBenchmark: noBenchmark,
	})

	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "text":
		state := "NOT LISTENING"
		if status.Ready {
			state = "READY"
		} else if status.Listening {
			state = "LISTENING (NOT READY)"
		}
		fmt.Fprintf(&buf, "%-16s %s\n", "STATUS:", state)
		fmt.Fprintf(&buf, "%-16s %s\n", "PROVIDER:", status.Provider)
		fmt.Fprintf(&buf, "%-16s %s\n", "ENDPOINT:", status.BaseURL)
		if status.ActiveModel != "" {
			fmt.Fprintf(&buf, "%-16s %s\n", "MODEL:", status.ActiveModel)
		}
		if len(status.ServedModels) > 0 {
			fmt.Fprintf(&buf, "%-16s %s\n", "SERVED MODELS:", strings.Join(status.ServedModels, ", "))
		}
		fmt.Fprintf(&buf, "%-16s %dms\n", "LATENCY:", status.LatencyMs)
		fmt.Fprintf(&buf, "%-16s %.2f tok/s\n", "SPEED:", status.TokensPerSec)
		fmt.Fprintf(&buf, "%-16s %s\n", "BREAKER STATE:", status.BreakerState)
		if status.Message != "" {
			fmt.Fprintf(&buf, "%-16s %s\n", "MESSAGE:", status.Message)
		}
	case "json":
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(status); err != nil {
			return err
		}
	case "yaml", "yml":
		data, err := yaml.Marshal(status)
		if err != nil {
			return err
		}
		buf.Write(data)
	default:
		return errfmt.Errorf("unsupported format %q: supported formats are table, text, json, yaml", format)
	}

	_, _ = cmd.OutOrStdout().Write(buf.Bytes())
	if !status.Ready {
		if status.Error != "" {
			return errfmt.Errorf("%s", status.Error)
		}
		return errfmt.Errorf("%s", status.Message)
	}
	return nil
}
