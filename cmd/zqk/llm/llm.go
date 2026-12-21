package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cliapp "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/configsync"
	"github.com/zqk-os/zqk/pkg/errfmt"
	llmpkg "github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	probeSystemPrompt = "Respond with a single word: OK."
	probeUserPrompt   = "OK"
)

// ProviderProfileView is the serialized output representation for `zqk llm list`.
type ProviderProfileView struct {
	Provider         string   `json:"provider" yaml:"provider"`
	DisplayName      string   `json:"display_name" yaml:"display_name"`
	BaseURL          string   `json:"base_url" yaml:"base_url"`
	DefaultModel     string   `json:"default_model" yaml:"default_model"`
	AuthEnvVar       string   `json:"auth_env_var,omitempty" yaml:"auth_env_var,omitempty"`
	LocalAirGapped   bool     `json:"local_air_gapped" yaml:"local_air_gapped"`
	MaxContextTokens int      `json:"max_context_tokens" yaml:"max_context_tokens"`
	Capabilities     []string `json:"capabilities" yaml:"capabilities"`
}

// ProviderSelectResult is the serialized output representation for `zqk llm select`.
type ProviderSelectResult struct {
	ConfigPath         string `json:"config_path" yaml:"config_path"`
	Provider           string `json:"provider" yaml:"provider"`
	BaseURL            string `json:"base_url" yaml:"base_url"`
	ChatModel          string `json:"chat_model" yaml:"chat_model"`
	RequiredEnvVar     string `json:"required_env_var,omitempty" yaml:"required_env_var,omitempty"`
	SecondaryProvider  string `json:"secondary_provider,omitempty" yaml:"secondary_provider,omitempty"`
	SecondaryBaseURL   string `json:"secondary_base_url,omitempty" yaml:"secondary_base_url,omitempty"`
	SecondaryChatModel string `json:"secondary_chat_model,omitempty" yaml:"secondary_chat_model,omitempty"`
	SecondaryEnvVar    string `json:"secondary_env_var,omitempty" yaml:"secondary_env_var,omitempty"`
}

// ProviderProbeResult is the serialized output representation for `zqk llm test`.
type ProviderProbeResult struct {
	Provider      string  `json:"provider" yaml:"provider"`
	Model         string  `json:"model" yaml:"model"`
	BaseURL       string  `json:"base_url" yaml:"base_url"`
	Reachable     bool    `json:"reachable" yaml:"reachable"`
	LatencyMs     int64   `json:"latency_ms" yaml:"latency_ms"`
	TokensPerSec  float64 `json:"tokens_per_sec" yaml:"tokens_per_sec"`
	BreakerState  string  `json:"breaker_state" yaml:"breaker_state"`
	ResponseBrief string  `json:"response_brief,omitempty" yaml:"response_brief,omitempty"`
	Error         string  `json:"error,omitempty" yaml:"error,omitempty"`
}

// NewLLMCmd creates the top-level `zqk llm` command group.
func NewLLMCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmCommandBuilder(), &cobra.Command{
		Use:   "llm",
		Short: "Manage model provider profiles, selection, and connectivity probes",
	})

	cmd.AddCommand(newListCmd())
	cmd.AddCommand(newSelectCmd())
	cmd.AddCommand(newTestCmd())
	cmd.AddCommand(newInspectCmd())
	cmd.AddCommand(newServeCmd())
	cmd.AddCommand(newStatusCmd())

	cliapp.RequireNoSessionOrStorage(cmd)

	return cmd
}

func newListCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmListCommandBuilder(), &cobra.Command{
		RunE: runLLMList,
	})
}

func newSelectCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmSelectCommandBuilder(), &cobra.Command{
		RunE: runLLMSelect,
	})
}

func newTestCmd() *cobra.Command {
	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewLlmTestCommandBuilder(), &cobra.Command{
		RunE: runLLMTest,
	})
	annotateModelTimeoutClass(cmd)
	return cmd
}

func runLLMList(cmd *cobra.Command, _ []string) error {
	format, err := process.CheckContextActivityAndFormat(cmd.Context(), cmd.Flags())
	if err != nil {
		return err
	}
	presets := llmpkg.OpenWeightPresets()
	views := make([]ProviderProfileView, 0, len(presets))
	for _, p := range presets {
		caps := make([]string, 0, len(p.Capabilities))
		for _, c := range p.Capabilities {
			caps = append(caps, string(c))
		}
		views = append(views, ProviderProfileView{
			Provider:         string(p.EngineType),
			DisplayName:      p.DisplayName,
			BaseURL:          p.BaseURL,
			DefaultModel:     p.DefaultModel,
			AuthEnvVar:       p.AuthEnvVar,
			LocalAirGapped:   p.LocalAirGapped,
			MaxContextTokens: p.MaxContextTokens,
			Capabilities:     caps,
		})
	}

	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "table", "text":
		fmt.Fprintf(&buf, "%-12s %-28s %-38s %-20s %s\n", "PROVIDER", "NAME", "BASE URL", "AUTH ENV", "CAPABILITIES")
		for _, v := range views {
			authEnv := v.AuthEnvVar
			if authEnv == "" {
				authEnv = "(local/none)"
			}
			fmt.Fprintf(&buf, "%-12s %-28s %-38s %-20s %s\n",
				v.Provider, v.DisplayName, v.BaseURL, authEnv, strings.Join(v.Capabilities, ","))
		}
	case "json":
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		if err := enc.Encode(views); err != nil {
			return err
		}
	case "yaml", "yml":
		data, err := yaml.Marshal(views)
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

func runLLMSelect(cmd *cobra.Command, args []string) error {
	if err := process.CheckContextActivity(cmd.Context()); err != nil {
		return err
	}

	primaryName := strings.ToLower(strings.TrimSpace(args[0]))
	preset, ok := llmpkg.LookupOpenWeightPreset(llmpkg.ProviderEngineType(primaryName))
	if !ok {
		return errfmt.Errorf("unknown provider profile %q; run `zqk llm list` to inspect shipped profiles", primaryName)
	}

	secondaryName, _ := cmd.Flags().GetString("secondary")
	modelOverride, _ := cmd.Flags().GetString("model")
	baseURLOverride, _ := cmd.Flags().GetString("base-url")
	secondaryModelOverride, _ := cmd.Flags().GetString("secondary-model")
	projectRoot, _ := cmd.Flags().GetString("project-root")
	format, _ := cmd.Flags().GetString("format")

	if strings.TrimSpace(projectRoot) == "" {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return errfmt.Newf("determine working directory").Wrap(err)
		}
		projectRoot = cwd
	}

	selectedBaseURL := preset.BaseURL
	if strings.TrimSpace(baseURLOverride) != "" {
		selectedBaseURL = strings.TrimSpace(baseURLOverride)
	}
	selectedModel := preset.DefaultModel
	if strings.TrimSpace(modelOverride) != "" {
		selectedModel = strings.TrimSpace(modelOverride)
	}

	res := ProviderSelectResult{
		Provider:       string(preset.EngineType),
		BaseURL:        selectedBaseURL,
		ChatModel:      selectedModel,
		RequiredEnvVar: preset.AuthEnvVar,
	}

	var secPreset llmpkg.OpenWeightProviderPreset
	if trimmedSec := strings.ToLower(strings.TrimSpace(secondaryName)); trimmedSec != "" {
		var secOK bool
		secPreset, secOK = llmpkg.LookupOpenWeightPreset(llmpkg.ProviderEngineType(trimmedSec))
		if !secOK {
			return errfmt.Errorf("unknown secondary provider profile %q; run `zqk llm list` to inspect shipped profiles", trimmedSec)
		}
		secModel := secPreset.DefaultModel
		if strings.TrimSpace(secondaryModelOverride) != "" {
			secModel = strings.TrimSpace(secondaryModelOverride)
		}
		res.SecondaryProvider = string(secPreset.EngineType)
		res.SecondaryBaseURL = secPreset.BaseURL
		res.SecondaryChatModel = secModel
		res.SecondaryEnvVar = secPreset.AuthEnvVar
	}

	cfgDir := filepath.Join(projectRoot, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		return errfmt.Newf("create config directory %s", cfgDir).Wrap(err)
	}
	cfgPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)
	res.ConfigPath = cfgPath

	rootMap := map[string]any{}
	if existing, err := fileutil.ReadFile(cfgPath); err == nil && len(bytes.TrimSpace(existing)) > 0 {
		if uerr := yaml.Unmarshal(existing, &rootMap); uerr != nil {
			return errfmt.Newf("parse existing %s", cfgPath).Wrap(uerr)
		}
	}

	llmMap, _ := rootMap["llm"].(map[string]any)
	if llmMap == nil {
		llmMap = map[string]any{}
	}
	llmMap["provider"] = res.Provider
	llmMap["base_url"] = res.BaseURL
	llmMap["chat_model"] = res.ChatModel
	// Never write API keys into config/zqk.yaml.
	delete(llmMap, "api_key")
	delete(llmMap, "secondary_api_key")
	if res.SecondaryProvider != "" {
		llmMap["secondary_provider"] = res.SecondaryProvider
		llmMap["secondary_base_url"] = res.SecondaryBaseURL
		llmMap["secondary_chat_model"] = res.SecondaryChatModel
	}
	rootMap["llm"] = llmMap

	outBytes, err := yaml.Marshal(rootMap)
	if err != nil {
		return errfmt.Newf("marshal %s", cfgPath).Wrap(err)
	}
	if err := fileutil.WriteFile(cfgPath, outBytes, paths.FilePerm644); err != nil {
		return errfmt.Newf("write %s", cfgPath).Wrap(err)
	}

	var buf bytes.Buffer
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "table":
		fmt.Fprintf(&buf, "Selected LLM provider: %s\n", res.Provider)
		fmt.Fprintf(&buf, "Base URL:              %s\n", res.BaseURL)
		fmt.Fprintf(&buf, "Chat Model:            %s\n", res.ChatModel)
		if res.RequiredEnvVar != "" {
			fmt.Fprintf(&buf, "Required Auth Env:     %s (not written to config; export in your shell)\n", res.RequiredEnvVar)
		} else {
			fmt.Fprintf(&buf, "Required Auth Env:     none (local endpoint)\n")
		}
		if res.SecondaryProvider != "" {
			fmt.Fprintf(&buf, "Secondary Provider:    %s (%s, model=%s)\n", res.SecondaryProvider, res.SecondaryBaseURL, res.SecondaryChatModel)
			if res.SecondaryEnvVar != "" {
				fmt.Fprintf(&buf, "Secondary Auth Env:    %s\n", res.SecondaryEnvVar)
			}
		}
		fmt.Fprintf(&buf, "Config Updated:        %s\n", res.ConfigPath)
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
		return errfmt.Errorf("unsupported format %q: supported formats are text, json, yaml", format)
	}

	_, err = cmd.OutOrStdout().Write(buf.Bytes())
	return err
}

func runLLMTest(cmd *cobra.Command, args []string) error {
	return withLLMProbe(cmd, args, func(settings llmProbeSettings) error {
		cfg := settings.cfg
		format := settings.format
		probeCtx := settings.probeCtx
		client := llmpkg.NewClient(probeCtx, cfg)
		if rc, ok := client.(*llmpkg.ResilientClient); ok {
			rc.SetAllowMockFallback(false)
		}

		endpoint := cfg.BaseURL
		if strings.TrimSpace(endpoint) == "" {
			endpoint = cfg.Provider
		}

		start := time.Now()
		resp, probeErr := client.GenerateCompletion(probeCtx, probeUserPrompt, probeSystemPrompt)
		elapsed := time.Since(start)

		breakerState := string(llmpkg.GetCircuitBreaker(endpoint).State())
		tokensPerSec := 0.0
		if probeErr == nil && elapsed > 0 {
			approxTokens := float64(len(strings.Fields(resp)))
			if approxTokens < 1 {
				approxTokens = 1
			}
			tokensPerSec = approxTokens / elapsed.Seconds()
		}

		result := ProviderProbeResult{
			Provider:     cfg.Provider,
			Model:        cfg.ChatModel,
			BaseURL:      cfg.BaseURL,
			Reachable:    probeErr == nil,
			LatencyMs:    elapsed.Milliseconds(),
			TokensPerSec: tokensPerSec,
			BreakerState: breakerState,
		}
		if probeErr != nil {
			result.Error = probeErr.Error()
		} else {
			trimmed := strings.TrimSpace(resp)
			if len(trimmed) > 80 {
				trimmed = trimmed[:80] + "..."
			}
			result.ResponseBrief = trimmed
		}

		var buf bytes.Buffer
		switch strings.ToLower(strings.TrimSpace(format)) {
		case "", "text", "table":
			status := "OK"
			if !result.Reachable {
				status = "FAILED"
			}
			fmt.Fprintf(&buf, "Status:         %s\n", status)
			fmt.Fprintf(&buf, "Provider:       %s\n", result.Provider)
			fmt.Fprintf(&buf, "Model:          %s\n", result.Model)
			fmt.Fprintf(&buf, "Base URL:       %s\n", result.BaseURL)
			fmt.Fprintf(&buf, "Latency:        %dms\n", result.LatencyMs)
			fmt.Fprintf(&buf, "Tokens/sec:     %.2f\n", result.TokensPerSec)
			fmt.Fprintf(&buf, "Breaker State:  %s\n", result.BreakerState)
			if result.Error != "" {
				fmt.Fprintf(&buf, "Error:          %s\n", result.Error)
			}
		case "json":
			enc := json.NewEncoder(&buf)
			enc.SetIndent("", "  ")
			if err := enc.Encode(result); err != nil {
				return err
			}
		case "yaml", "yml":
			data, err := yaml.Marshal(result)
			if err != nil {
				return err
			}
			buf.Write(data)
		default:
			return errfmt.Errorf("unsupported format %q: supported formats are text, json, yaml", format)
		}

		_, _ = cmd.OutOrStdout().Write(buf.Bytes())
		if probeErr != nil {
			return errfmt.Errorf("provider %q (%s) probe failed (breaker=%s): %w", result.Provider, result.BaseURL, result.BreakerState, probeErr)
		}
		return nil
	})
}

// annotateModelTimeoutClass marks cmd as a model-class command for timeout handling.
func annotateModelTimeoutClass(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[configsync.AnnotationTimeoutClass] = "model"
}

// llmProbeSettings holds the provider configuration resolved for an LLM probe command.
type llmProbeSettings struct {
	cfg         *llmpkg.Config
	format      string
	noBenchmark bool
	probeCtx    context.Context
	cancel      context.CancelFunc
}

// prepareLLMProbe resolves provider flags, applies overrides, and creates the probe context.
func prepareLLMProbe(cmd *cobra.Command, args []string) (llmProbeSettings, error) {
	modelOverride, _ := cmd.Flags().GetString("model")
	baseURLOverride, _ := cmd.Flags().GetString("base-url")
	timeout, _ := cmd.Flags().GetDuration("timeout")
	format, _ := cmd.Flags().GetString("format")
	noBenchmark, _ := cmd.Flags().GetBool("no-benchmark")

	cfg := llmpkg.DefaultConfig(cmd.Context())
	if len(args) > 0 {
		target := strings.ToLower(strings.TrimSpace(args[0]))
		preset, ok := llmpkg.LookupOpenWeightPreset(llmpkg.ProviderEngineType(target))
		if !ok {
			return llmProbeSettings{}, errfmt.Errorf("unknown provider profile %q; run `zqk llm list` to inspect shipped profiles", target)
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
	}
	return llmProbeSettings{cfg: cfg, format: format, noBenchmark: noBenchmark, probeCtx: probeCtx, cancel: cancel}, nil
}

func withLLMProbe(cmd *cobra.Command, args []string, fn func(settings llmProbeSettings) error) error {
	if err := process.CheckContextActivity(cmd.Context()); err != nil {
		return err
	}
	settings, err := prepareLLMProbe(cmd, args)
	if err != nil {
		return err
	}
	if settings.cancel != nil {
		defer settings.cancel()
	}
	return fn(settings)
}
