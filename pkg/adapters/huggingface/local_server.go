package huggingface

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// LocalServeOptions configures the thin local serving adapter.
type LocalServeOptions struct {
	Runtime         string
	Host            string
	Port            int
	Start           bool
	Register        bool
	ProjectRoot     string
	ColdLoadTimeout time.Duration
	InspectOptions  InspectOptions
	Registry        *llm.EngineRegistry
	// StartProcessFn overrides process launching for deterministic unit tests.
	StartProcessFn func(binary string, args []string) (int, error)
	// ReadinessClient overrides the HTTP client used to poll /v1/models.
	ReadinessClient *http.Client
}

// LocalServeResult describes the outcome of preparing or starting a local OpenAI-compatible
// server for a Hugging Face checkpoint.
type LocalServeResult struct {
	Target          string           `json:"target" yaml:"target"`
	Format          CheckpointFormat `json:"format" yaml:"format"`
	SelectedRuntime string           `json:"selected_runtime" yaml:"selected_runtime"`
	Installed       bool             `json:"installed" yaml:"installed"`
	BinaryPath      string           `json:"binary_path,omitempty" yaml:"binary_path,omitempty"`
	BaseURL         string           `json:"base_url" yaml:"base_url"`
	ModelID         string           `json:"model_id" yaml:"model_id"`
	Command         string           `json:"command" yaml:"command"`
	Args            []string         `json:"args,omitempty" yaml:"args,omitempty"`
	Started         bool             `json:"started" yaml:"started"`
	AlreadyRunning  bool             `json:"already_running" yaml:"already_running"`
	PID             int              `json:"pid,omitempty" yaml:"pid,omitempty"`
	Registered      bool             `json:"registered" yaml:"registered"`
	ConfigPath      string           `json:"config_path,omitempty" yaml:"config_path,omitempty"`
	InstallHint     string           `json:"install_hint,omitempty" yaml:"install_hint,omitempty"`
	Warnings        []string         `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	Checkpoint      *CheckpointInfo  `json:"checkpoint,omitempty" yaml:"checkpoint,omitempty"`
}

// LocalServerAdapter is a thin vendor/runtime adapter that detects a suitable local
// OpenAI-compatible runtime for a Hugging Face checkpoint, starts it (or prints exact
// install/start guidance), and registers its address as a provider profile.
type LocalServerAdapter struct{}

// PrepareOrServe inspects target, selects a compatible local runtime, optionally starts
// the server and waits for /v1/models readiness, and registers the provider profile.
func (LocalServerAdapter) PrepareOrServe(ctx context.Context, target string, opts LocalServeOptions) (*LocalServeResult, error) {
	info, err := InspectCheckpoint(ctx, target, opts.InspectOptions)
	if err != nil {
		return nil, err
	}

	selected, ok := selectRuntimeCandidate(info.Runtimes, opts.Runtime)
	if !ok {
		return nil, fmt.Errorf("no compatible local runtime found for checkpoint format %q (requested=%q)", info.Format, opts.Runtime)
	}

	host, port, bin, args := resolveLocalServeCommand(selected, opts)
	baseURL := fmt.Sprintf("http://%s:%d/v1", host, port)
	res := &LocalServeResult{
		Target:          target,
		Format:          info.Format,
		SelectedRuntime: selected.Name,
		Installed:       selected.Installed,
		BinaryPath:      selected.BinaryPath,
		BaseURL:         baseURL,
		ModelID:         deriveLocalModelID(info),
		Command:         formatCommandLine(append([]string{bin}, args...)),
		Args:            args,
		InstallHint:     selected.InstallHint,
		Warnings:        append([]string{}, info.Warnings...),
		Checkpoint:      info,
	}

	readinessClient := opts.ReadinessClient
	if readinessClient == nil {
		readinessClient = &http.Client{Timeout: 3 * time.Second}
	}

	// Check if a server is already listening at baseURL.
	if models, listening := probeModelsEndpoint(ctx, readinessClient, baseURL, ""); listening {
		res.AlreadyRunning = true
		if len(models) > 0 {
			res.ModelID = models[0]
		}
	}

	if err := startLocalRuntimeIfNeeded(ctx, selected, bin, args, opts, readinessClient, res); err != nil {
		return res, err
	}

	if err := registerLocalServerEndpoint(opts, info, res); err != nil {
		return res, err
	}

	return res, nil
}

func resolveLocalServeCommand(selected RuntimeCandidate, opts LocalServeOptions) (host string, port int, bin string, args []string) {
	host = strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	port = opts.Port
	if port <= 0 {
		port = selected.DefaultPort
	}
	args = overrideHostPortArgs(selected.Name, selected.ServeArgs, host, port)
	bin = selected.Name
	if selected.Name == "text-generation-inference" {
		bin = "text-generation-launcher"
	}
	if selected.BinaryPath != "" {
		bin = selected.BinaryPath
	}
	return host, port, bin, args
}

func startLocalRuntimeIfNeeded(
	ctx context.Context,
	selected RuntimeCandidate,
	bin string,
	args []string,
	opts LocalServeOptions,
	readinessClient *http.Client,
	res *LocalServeResult,
) error {
	if !opts.Start || res.AlreadyRunning {
		return nil
	}
	if !selected.Installed {
		return fmt.Errorf("runtime %q is not installed; install it with: %s", selected.Name, selected.InstallHint)
	}
	startFn := opts.StartProcessFn
	if startFn == nil {
		startFn = startDetachedServerProcess
	}
	pid, serr := startFn(bin, args)
	if serr != nil {
		return fmt.Errorf("failed starting %s server: %w", selected.Name, serr)
	}
	res.Started = true
	res.PID = pid

	coldTimeout := opts.ColdLoadTimeout
	if coldTimeout <= 0 {
		coldTimeout = llm.DefaultColdLoadLLMTimeout
	}
	models, werr := waitForServerReady(ctx, readinessClient, res.BaseURL, coldTimeout)
	if werr != nil {
		return fmt.Errorf("started %s (pid=%d) but server did not become ready at %s within %s: %w", selected.Name, pid, res.BaseURL, coldTimeout, werr)
	}
	if len(models) > 0 {
		res.ModelID = models[0]
	}
	return nil
}

func registerLocalServerEndpoint(opts LocalServeOptions, info *CheckpointInfo, res *LocalServeResult) error {
	if !opts.Register || (!res.AlreadyRunning && !res.Started && opts.Start) {
		return nil
	}
	if opts.Registry != nil {
		if regErr := opts.Registry.Register(llm.EndpointProfile{
			EngineType:       llm.EngineHuggingFaceLocal,
			BaseURL:          res.BaseURL,
			DefaultModel:     res.ModelID,
			MaxContextTokens: maxContextOrDefault(info.ContextLength),
			SupportsTools:    true,
			IsHealthy:        res.AlreadyRunning || res.Started,
		}); regErr != nil {
			logging.LogSwallowedError(regErr)
		}
	}
	if strings.TrimSpace(opts.ProjectRoot) != "" {
		cfgPath, rerr := registerLocalProviderInConfig(opts.ProjectRoot, res.BaseURL, res.ModelID)
		if rerr != nil {
			return rerr
		}
		res.Registered = true
		res.ConfigPath = cfgPath
	}
	return nil
}

func selectRuntimeCandidate(candidates []RuntimeCandidate, requested string) (RuntimeCandidate, bool) {
	req := strings.ToLower(strings.TrimSpace(requested))
	if req != "" {
		for _, c := range candidates {
			if strings.EqualFold(c.Name, req) {
				return c, true
			}
		}
		return RuntimeCandidate{}, false
	}
	for _, c := range candidates {
		if c.Recommended {
			return c, true
		}
	}
	if len(candidates) > 0 {
		return candidates[0], true
	}
	return RuntimeCandidate{}, false
}

func overrideHostPortArgs(runtimeName string, orig []string, host string, port int) []string {
	out := append([]string{}, orig...)
	portStr := strconv.Itoa(port)
	for i := 0; i < len(out); i++ {
		if (out[i] == "--port" || out[i] == "-p") && i+1 < len(out) {
			out[i+1] = portStr
		}
		if (out[i] == "--host" || out[i] == "--hostname") && i+1 < len(out) {
			out[i+1] = host
		}
	}
	_ = runtimeName
	return out
}

func deriveLocalModelID(info *CheckpointInfo) string {
	if info == nil {
		return defaultLocalModel
	}
	if info.RepoID != "" {
		return info.RepoID
	}
	if info.LocalPath != "" {
		return filepath.Base(info.LocalPath)
	}
	return defaultLocalModel
}

func maxContextOrDefault(n int) int {
	if n > 0 {
		return n
	}
	return 32768
}

func startDetachedServerProcess(binary string, args []string) (int, error) {
	cmd := exec.Command(binary, args...) //nolint:gosec // G204: explicit runtime binary resolved via LookPath with argv slice (no shell)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		if relErr := cmd.Process.Release(); relErr != nil {
			logging.LogSwallowedError(relErr)
		}
	}
	return pid, nil
}

func waitForServerReady(ctx context.Context, client *http.Client, baseURL string, timeout time.Duration) ([]string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		if models, ok := probeModelsEndpoint(waitCtx, client, baseURL, ""); ok {
			return models, nil
		}
		select {
		case <-waitCtx.Done():
			return nil, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func registerLocalProviderInConfig(projectRoot, baseURL, modelID string) (string, error) {
	cfgDir := filepath.Join(projectRoot, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		return "", fmt.Errorf("failed creating config directory %s: %w", cfgDir, err)
	}
	cfgPath := filepath.Join(cfgDir, paths.ZqkConfigFileName)

	rootMap := map[string]any{}
	if existing, err := fileutil.ReadFile(cfgPath); err == nil && len(bytes.TrimSpace(existing)) > 0 {
		if uerr := yaml.Unmarshal(existing, &rootMap); uerr != nil {
			return "", fmt.Errorf("failed parsing existing %s: %w", cfgPath, uerr)
		}
	}

	llmMap, _ := rootMap["llm"].(map[string]any)
	if llmMap == nil {
		llmMap = map[string]any{}
	}
	llmMap["provider"] = LocalProviderID
	llmMap["base_url"] = baseURL
	llmMap["chat_model"] = modelID
	// Never write API keys into config/zqk.yaml.
	delete(llmMap, "api_key")
	delete(llmMap, "secondary_api_key")
	rootMap["llm"] = llmMap

	outBytes, err := yaml.Marshal(rootMap)
	if err != nil {
		return "", fmt.Errorf("failed marshaling %s: %w", cfgPath, err)
	}
	if err := fileutil.WriteFile(cfgPath, outBytes, paths.FilePerm644); err != nil {
		return "", fmt.Errorf("failed writing %s: %w", cfgPath, err)
	}
	return cfgPath, nil
}
