package huggingface

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// CheckpointFormat identifies the serialized weight format of a model checkpoint.
type CheckpointFormat string

const (
	FormatSafetensors CheckpointFormat = "safetensors"
	FormatGGUF        CheckpointFormat = "gguf"
	FormatUnknown     CheckpointFormat = "unknown"

	defaultHubAPIBaseURL      = "https://huggingface.co"
	maxSafetensorsHeaderBytes = 64 << 20 // 64 MiB safety cap
	maxHubAPIResponseBytes    = 8 << 20  // 8 MiB safety cap
	maxMetadataFileBytes      = 4 << 20  // 4 MiB safety cap
)

// MemoryEstimate reports estimated VRAM and system RAM requirements along with the
// transparent formula used to compute them.
type MemoryEstimate struct {
	WeightBytes             int64   `json:"weight_bytes" yaml:"weight_bytes"`
	WeightHuman             string  `json:"weight_human" yaml:"weight_human"`
	DType                   string  `json:"dtype,omitempty" yaml:"dtype,omitempty"`
	Quantization            string  `json:"quantization,omitempty" yaml:"quantization,omitempty"`
	BytesPerParam           float64 `json:"bytes_per_param,omitempty" yaml:"bytes_per_param,omitempty"`
	KVCacheAndOverheadBytes int64   `json:"kv_cache_and_overhead_bytes" yaml:"kv_cache_and_overhead_bytes"`
	EstimatedVRAMBytes      int64   `json:"estimated_vram_bytes" yaml:"estimated_vram_bytes"`
	EstimatedVRAMHuman      string  `json:"estimated_vram_human" yaml:"estimated_vram_human"`
	EstimatedRAMBytes       int64   `json:"estimated_ram_bytes" yaml:"estimated_ram_bytes"`
	EstimatedRAMHuman       string  `json:"estimated_ram_human" yaml:"estimated_ram_human"`
	Formula                 string  `json:"formula" yaml:"formula"`
}

// RuntimeCandidate describes a local inference runtime compatible with a checkpoint.
type RuntimeCandidate struct {
	Name         string   `json:"name" yaml:"name"`
	Installed    bool     `json:"installed" yaml:"installed"`
	BinaryPath   string   `json:"binary_path,omitempty" yaml:"binary_path,omitempty"`
	DefaultPort  int      `json:"default_port" yaml:"default_port"`
	ServeCommand string   `json:"serve_command" yaml:"serve_command"`
	ServeArgs    []string `json:"serve_args,omitempty" yaml:"serve_args,omitempty"`
	InstallHint  string   `json:"install_hint" yaml:"install_hint"`
	Recommended  bool     `json:"recommended" yaml:"recommended"`
	Notes        string   `json:"notes,omitempty" yaml:"notes,omitempty"`
}

// CheckpointInfo summarizes detected metadata, size, memory requirements, mount status,
// and compatible local serving runtimes for a local checkpoint or Hub repository.
type CheckpointInfo struct {
	Target          string             `json:"target" yaml:"target"`
	Source          string             `json:"source" yaml:"source"` // "local" or "hub"
	LocalPath       string             `json:"local_path,omitempty" yaml:"local_path,omitempty"`
	RepoID          string             `json:"repo_id,omitempty" yaml:"repo_id,omitempty"`
	Format          CheckpointFormat   `json:"format" yaml:"format"`
	ModelType       string             `json:"model_type,omitempty" yaml:"model_type,omitempty"`
	Architectures   []string           `json:"architectures,omitempty" yaml:"architectures,omitempty"`
	DType           string             `json:"dtype,omitempty" yaml:"dtype,omitempty"`
	Quantization    string             `json:"quantization,omitempty" yaml:"quantization,omitempty"`
	ParameterCount  int64              `json:"parameter_count,omitempty" yaml:"parameter_count,omitempty"`
	WeightFiles     []string           `json:"weight_files,omitempty" yaml:"weight_files,omitempty"`
	WeightBytes     int64              `json:"weight_bytes" yaml:"weight_bytes"`
	TotalBytes      int64              `json:"total_bytes" yaml:"total_bytes"`
	HumanSize       string             `json:"human_size" yaml:"human_size"`
	ContextLength   int                `json:"context_length,omitempty" yaml:"context_length,omitempty"`
	HasConfig       bool               `json:"has_config" yaml:"has_config"`
	HasTokenizer    bool               `json:"has_tokenizer" yaml:"has_tokenizer"`
	HasChatTemplate bool               `json:"has_chat_template" yaml:"has_chat_template"`
	License         string             `json:"license,omitempty" yaml:"license,omitempty"`
	PipelineTag     string             `json:"pipeline_tag,omitempty" yaml:"pipeline_tag,omitempty"`
	LibraryName     string             `json:"library_name,omitempty" yaml:"library_name,omitempty"`
	ModelCardTags   []string           `json:"model_card_tags,omitempty" yaml:"model_card_tags,omitempty"`
	LocalCachePath  string             `json:"local_cache_path,omitempty" yaml:"local_cache_path,omitempty"`
	Memory          MemoryEstimate     `json:"memory" yaml:"memory"`
	Runtimes        []RuntimeCandidate `json:"runtimes" yaml:"runtimes"`
	Mount           *MountInfo         `json:"mount,omitempty" yaml:"mount,omitempty"`
	Warnings        []string           `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// InspectOptions configures checkpoint inspection and allows deterministic injection in tests.
type InspectOptions struct {
	HubAPIBaseURL string
	HTTPClient    *http.Client
	AuthToken     string
	LookPathFn    func(file string) (string, error)
	GOOS          string
	GOARCH        string
	MountOptions  MountOptions
}

// InspectCheckpoint inspects either a local checkpoint path (directory or .gguf file)
// or a Hugging Face Hub repository ID (e.g. "Qwen/Qwen2.5-Coder-7B-Instruct").
func InspectCheckpoint(ctx context.Context, target string, opts InspectOptions) (*CheckpointInfo, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil, fmt.Errorf("checkpoint path or Hugging Face Hub repository ID is required")
	}

	if opts.LookPathFn == nil {
		opts.LookPathFn = exec.LookPath
	}
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.GOARCH == "" {
		opts.GOARCH = runtime.GOARCH
	}

	// 1. Check if target exists on local disk.
	if st, err := os.Stat(trimmed); err == nil {
		return inspectLocalCheckpoint(trimmed, st, opts)
	}

	// 2. Otherwise check if target is a Hub repository ID or Hub URL.
	if repoID, ok := normalizeHubRepoID(trimmed); ok {
		return inspectHubCheckpoint(ctx, trimmed, repoID, opts)
	}

	return nil, fmt.Errorf("path %q does not exist locally and is not a valid Hugging Face Hub repository ID (expected <owner>/<model>)", trimmed)
}

func inspectLocalCheckpoint(rawPath string, st os.FileInfo, opts InspectOptions) (*CheckpointInfo, error) {
	absPath, err := filepath.Abs(rawPath)
	if err != nil {
		absPath = rawPath
	}

	info := &CheckpointInfo{
		Target:    rawPath,
		Source:    "local",
		LocalPath: absPath,
		Format:    FormatUnknown,
	}

	var dirPath, primaryGGUF string
	var safetensorsFiles []string
	if !st.IsDir() {
		dirPath, primaryGGUF, safetensorsFiles = inspectLocalCheckpointFile(absPath, st, info)
	} else {
		var dirErr error
		dirPath, primaryGGUF, safetensorsFiles, dirErr = inspectLocalCheckpointDir(absPath, info)
		if dirErr != nil {
			return nil, dirErr
		}
	}

	cfgMeta := enrichLocalCheckpointMetadata(dirPath, safetensorsFiles, info)

	if info.TotalBytes == 0 {
		info.TotalBytes = info.WeightBytes
	}
	info.HumanSize = formatBytes(info.TotalBytes)
	info.Memory = estimateMemory(info, cfgMeta)

	// Detect mounted buckets / network filesystems.
	info.Mount = DetectMount(absPath, info.WeightBytes, opts.MountOptions)
	if info.Mount != nil && len(info.Mount.Warnings) > 0 {
		info.Warnings = append(info.Warnings, info.Mount.Warnings...)
	}

	// Detect compatible local runtimes.
	serveTarget := absPath
	if info.Format == FormatGGUF && primaryGGUF != "" {
		serveTarget = primaryGGUF
	}
	info.Runtimes = detectCompatibleRuntimes(info.Format, serveTarget, opts.LookPathFn, opts.GOOS, opts.GOARCH)

	if info.Format == FormatUnknown {
		info.Warnings = append(info.Warnings, "no .safetensors or .gguf weight files found in target path")
	}

	return info, nil
}

func inspectLocalCheckpointFile(absPath string, st os.FileInfo, info *CheckpointInfo) (dirPath, primaryGGUF string, safetensorsFiles []string) {
	info.TotalBytes = st.Size()
	lower := strings.ToLower(absPath)
	if strings.HasSuffix(lower, ".gguf") {
		info.Format = FormatGGUF
		info.WeightBytes = st.Size()
		info.WeightFiles = []string{filepath.Base(absPath)}
		primaryGGUF = absPath
		if q := inferGGUFQuantFromFilename(filepath.Base(absPath)); q != "" {
			info.Quantization = q
		}
		if !hasGGUFMagic(absPath) {
			info.Warnings = append(info.Warnings, fmt.Sprintf("file %s does not start with GGUF magic header", filepath.Base(absPath)))
		}
	} else if strings.HasSuffix(lower, ".safetensors") {
		info.Format = FormatSafetensors
		info.WeightBytes = st.Size()
		info.WeightFiles = []string{filepath.Base(absPath)}
		safetensorsFiles = []string{absPath}
	}
	return filepath.Dir(absPath), primaryGGUF, safetensorsFiles
}

func inspectLocalCheckpointDir(absPath string, info *CheckpointInfo) (dirPath, primaryGGUF string, safetensorsFiles []string, err error) {
	entries, rerr := os.ReadDir(absPath)
	if rerr != nil {
		return "", "", nil, fmt.Errorf("failed reading checkpoint directory %s: %w", absPath, rerr)
	}
	var ggufFiles []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		fi, ierr := entry.Info()
		if ierr != nil {
			continue
		}
		size := fi.Size()
		// Follow symlink to get actual target weight size (common in HF hub snapshot caches).
		if fi.Mode()&os.ModeSymlink != 0 {
			if resolved, serr := os.Stat(filepath.Join(absPath, name)); serr == nil {
				size = resolved.Size()
			}
		}
		info.TotalBytes += size
		lower := strings.ToLower(name)
		switch {
		case strings.HasSuffix(lower, ".safetensors"):
			safetensorsFiles = append(safetensorsFiles, filepath.Join(absPath, name))
			info.WeightFiles = append(info.WeightFiles, name)
			info.WeightBytes += size
		case strings.HasSuffix(lower, ".gguf"):
			ggufFiles = append(ggufFiles, filepath.Join(absPath, name))
			info.WeightFiles = append(info.WeightFiles, name)
			info.WeightBytes += size
		}
	}
	sort.Strings(safetensorsFiles)
	sort.Strings(ggufFiles)
	sort.Strings(info.WeightFiles)

	switch {
	case len(safetensorsFiles) > 0:
		info.Format = FormatSafetensors
		if len(ggufFiles) > 0 {
			info.Warnings = append(info.Warnings, "checkpoint contains both safetensors and GGUF files; reporting safetensors as primary format")
		}
	case len(ggufFiles) > 0:
		info.Format = FormatGGUF
		primaryGGUF = ggufFiles[0]
		if q := inferGGUFQuantFromFilename(filepath.Base(primaryGGUF)); q != "" {
			info.Quantization = q
		}
	}
	return absPath, primaryGGUF, safetensorsFiles, nil
}

func enrichLocalCheckpointMetadata(dirPath string, safetensorsFiles []string, info *CheckpointInfo) hfModelConfig {
	// Parse model.safetensors.index.json if present.
	if idxSize, ok := parseSafetensorsIndex(filepath.Join(dirPath, "model.safetensors.index.json")); ok {
		if info.Format == FormatUnknown {
			info.Format = FormatSafetensors
		}
		if info.WeightBytes == 0 && idxSize > 0 {
			info.WeightBytes = idxSize
		}
	}

	// Parse first safetensors binary header for dtype and parameter count.
	if len(safetensorsFiles) > 0 {
		if stDType, stParams, ok := parseSafetensorsHeader(safetensorsFiles[0]); ok {
			if info.DType == "" && stDType != "" {
				info.DType = stDType
			}
			// If single shard, parameter count is exact; for multi-shard, estimate from weight size below.
			if len(safetensorsFiles) == 1 && stParams > 0 {
				info.ParameterCount = stParams
			}
		}
	}

	// Parse config.json.
	var cfgMeta hfModelConfig
	if parsed, ok := parseModelConfigJSON(filepath.Join(dirPath, "config.json")); ok {
		cfgMeta = parsed
		info.HasConfig = true
		info.ModelType = cfgMeta.ModelType
		info.Architectures = cfgMeta.Architectures
		if cfgMeta.effectiveDType() != "" {
			info.DType = cfgMeta.effectiveDType()
		}
		if q := cfgMeta.effectiveQuantization(); q != "" {
			info.Quantization = q
		}
		if ctxLen := cfgMeta.effectiveContextLength(); ctxLen > 0 {
			info.ContextLength = ctxLen
		}
	}

	// Parse tokenizer_config.json.
	if tokCfg, ok := parseTokenizerConfigJSON(filepath.Join(dirPath, "tokenizer_config.json")); ok {
		info.HasTokenizer = true
		info.HasChatTemplate = strings.TrimSpace(tokCfg.ChatTemplate) != ""
		if info.ContextLength == 0 && tokCfg.ModelMaxLength > 0 && tokCfg.ModelMaxLength < 10_000_000 {
			info.ContextLength = int(tokCfg.ModelMaxLength)
		}
	} else if _, err := os.Stat(filepath.Join(dirPath, "tokenizer.json")); err == nil {
		info.HasTokenizer = true
	}

	// Parse README.md model card YAML frontmatter.
	if card, ok := parseModelCardFrontmatter(filepath.Join(dirPath, "README.md")); ok {
		info.License = card.License
		info.PipelineTag = card.PipelineTag
		info.LibraryName = card.LibraryName
		info.ModelCardTags = card.Tags
	}
	return cfgMeta
}

func inspectHubCheckpoint(ctx context.Context, rawTarget, repoID string, opts InspectOptions) (*CheckpointInfo, error) {
	hubResp, err := fetchHubModelResponse(ctx, repoID, opts)
	if err != nil {
		return nil, err
	}

	info := &CheckpointInfo{
		Target:        rawTarget,
		Source:        "hub",
		RepoID:        repoID,
		Format:        FormatUnknown,
		PipelineTag:   hubResp.PipelineTag,
		LibraryName:   hubResp.LibraryName,
		ModelCardTags: hubResp.Tags,
		ModelType:     hubResp.Config.ModelType,
		Architectures: hubResp.Config.Architectures,
	}

	populateHubWeightsAndMetadata(hubResp, info)

	if info.WeightBytes == 0 && info.ParameterCount > 0 {
		bpp := bytesPerParamForDType(info.DType, info.Quantization)
		info.WeightBytes = int64(float64(info.ParameterCount) * bpp)
	}
	if info.TotalBytes == 0 {
		info.TotalBytes = info.WeightBytes
	}
	info.HumanSize = formatBytes(info.TotalBytes)

	// Check if repo is already cached locally in HF hub cache.
	if cached := findLocalHFCacheSnapshot(repoID); cached != "" {
		info.LocalCachePath = cached
	}

	info.Memory = estimateMemory(info, hfModelConfig{})
	info.Runtimes = detectCompatibleRuntimes(info.Format, repoID, opts.LookPathFn, opts.GOOS, opts.GOARCH)

	return info, nil
}

func fetchHubModelResponse(ctx context.Context, repoID string, opts InspectOptions) (hfHubModelResponse, error) {
	var hubResp hfHubModelResponse
	baseURL := strings.TrimRight(strings.TrimSpace(opts.HubAPIBaseURL), "/")
	if baseURL == "" {
		baseURL = defaultHubAPIBaseURL
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	apiURL := fmt.Sprintf("%s/api/models/%s?blobs=true", baseURL, repoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return hubResp, fmt.Errorf("failed building Hub API request: %w", err)
	}
	token := strings.TrimSpace(opts.AuthToken)
	if token == "" {
		token = ResolveHFToken()
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return hubResp, fmt.Errorf("failed querying Hugging Face Hub API for %s: %w", repoID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return hubResp, fmt.Errorf("%s repository %q was not found (HTTP 404)", "Hugging Face Hub", repoID)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return hubResp, fmt.Errorf("%s repository %q requires authentication (HTTP %d); export HF_TOKEN", "Hugging Face Hub", repoID, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return hubResp, fmt.Errorf("%s API returned HTTP %d for %s", "Hugging Face Hub", resp.StatusCode, repoID)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHubAPIResponseBytes))
	if err != nil {
		return hubResp, fmt.Errorf("failed reading Hub API response: %w", err)
	}

	if err := json.Unmarshal(body, &hubResp); err != nil {
		return hubResp, fmt.Errorf("failed parsing Hub API response for %s: %w", repoID, err)
	}
	return hubResp, nil
}

func populateHubWeightsAndMetadata(hubResp hfHubModelResponse, info *CheckpointInfo) {
	var safetensorsCount, ggufCount int
	var safetensorsBytes, ggufBytes int64
	var firstGGUF string
	for _, s := range hubResp.Siblings {
		name := s.RFilename
		lower := strings.ToLower(name)
		size := s.Size
		if size == 0 && s.LFS != nil {
			size = s.LFS.Size
		}
		info.TotalBytes += size
		switch {
		case strings.HasSuffix(lower, ".safetensors"):
			safetensorsCount++
			safetensorsBytes += size
			info.WeightFiles = append(info.WeightFiles, name)
		case strings.HasSuffix(lower, ".gguf"):
			ggufCount++
			ggufBytes += size
			info.WeightFiles = append(info.WeightFiles, name)
			if firstGGUF == "" {
				firstGGUF = name
			}
		case lower == "config.json":
			info.HasConfig = true
		case lower == "tokenizer_config.json" || lower == "tokenizer.json":
			info.HasTokenizer = true
		}
	}

	if hubResp.Safetensors != nil && hubResp.Safetensors.Total > 0 {
		info.ParameterCount = hubResp.Safetensors.Total
		for dt := range hubResp.Safetensors.Parameters {
			info.DType = strings.ToLower(dt)
			break
		}
	}
	if hubResp.GGUF != nil {
		if hubResp.GGUF.Total > 0 && info.ParameterCount == 0 {
			info.ParameterCount = hubResp.GGUF.Total
		}
		if hubResp.GGUF.ContextLength > 0 {
			info.ContextLength = hubResp.GGUF.ContextLength
		}
		if hubResp.GGUF.Architecture != "" && info.ModelType == "" {
			info.ModelType = hubResp.GGUF.Architecture
		}
	}

	switch {
	case safetensorsCount > 0 || (hubResp.Safetensors != nil && hubResp.Safetensors.Total > 0):
		info.Format = FormatSafetensors
		info.WeightBytes = safetensorsBytes
	case ggufCount > 0 || hubResp.GGUF != nil:
		info.Format = FormatGGUF
		info.WeightBytes = ggufBytes
		if firstGGUF != "" {
			info.Quantization = inferGGUFQuantFromFilename(firstGGUF)
		}
	}
}

func estimateMemory(info *CheckpointInfo, cfg hfModelConfig) MemoryEstimate {
	bpp := bytesPerParamForDType(info.DType, info.Quantization)
	weightBytes := info.WeightBytes
	if weightBytes == 0 && info.ParameterCount > 0 {
		weightBytes = int64(math.Ceil(float64(info.ParameterCount) * bpp))
	}

	// KV cache + runtime overhead formula:
	// - 20% of weight size for KV cache & activations
	// - plus fixed runtime overhead (512 MiB for GGUF, 1 GiB for safetensors engines)
	kvOverhead := int64(math.Ceil(float64(weightBytes) * 0.20))
	if cfg.NumHiddenLayers > 0 && cfg.HiddenSize > 0 {
		// Standard 8K-context KV estimate in FP16: 2 (K+V) * layers * kv_dim * 8192 * 2 bytes.
		kvDim := cfg.HiddenSize
		if cfg.NumAttentionHeads > 0 && cfg.NumKeyValueHeads > 0 && cfg.NumKeyValueHeads <= cfg.NumAttentionHeads {
			kvDim = (cfg.HiddenSize / cfg.NumAttentionHeads) * cfg.NumKeyValueHeads
		}
		ctxTokens := int64(8192)
		if info.ContextLength > 0 && int64(info.ContextLength) < ctxTokens {
			ctxTokens = int64(info.ContextLength)
		}
		exactKV := int64(2) * int64(cfg.NumHiddenLayers) * int64(kvDim) * ctxTokens * 2
		if exactKV > kvOverhead {
			kvOverhead = exactKV
		}
	}

	const (
		ggufRuntimeOverheadBytes        = 512 * 1024 * 1024  // 512 MiB
		safetensorsRuntimeOverheadBytes = 1024 * 1024 * 1024 // 1 GiB
		ramHeadroomBytes                = 1024 * 1024 * 1024 // 1 GiB OS/loader headroom
	)
	runtimeOverhead := int64(safetensorsRuntimeOverheadBytes)
	if info.Format == FormatGGUF {
		runtimeOverhead = ggufRuntimeOverheadBytes
	}

	totalOverhead := kvOverhead + runtimeOverhead
	vramBytes := weightBytes + totalOverhead
	ramBytes := vramBytes + ramHeadroomBytes

	label := info.Quantization
	if label == "" {
		label = info.DType
	}
	if label == "" {
		label = "bf16/fp16"
	}

	formula := fmt.Sprintf("weights (%s, %s @ %.2f B/param) + KV/activation overhead (%s) + runtime overhead (%s)",
		formatBytes(weightBytes),
		label,
		bpp,
		formatBytes(kvOverhead),
		formatBytes(runtimeOverhead),
	)

	return MemoryEstimate{
		WeightBytes:             weightBytes,
		WeightHuman:             formatBytes(weightBytes),
		DType:                   info.DType,
		Quantization:            info.Quantization,
		BytesPerParam:           bpp,
		KVCacheAndOverheadBytes: totalOverhead,
		EstimatedVRAMBytes:      vramBytes,
		EstimatedVRAMHuman:      formatBytes(vramBytes),
		EstimatedRAMBytes:       ramBytes,
		EstimatedRAMHuman:       formatBytes(ramBytes),
		Formula:                 formula,
	}
}

func bytesPerParamForDType(dtype, quant string) float64 {
	q := strings.ToLower(strings.TrimSpace(quant))
	switch {
	case strings.Contains(q, "q2"):
		return 0.35
	case strings.Contains(q, "q3"):
		return 0.45
	case strings.Contains(q, "q4") || strings.Contains(q, "int4") || strings.Contains(q, "awq") || strings.Contains(q, "gptq") || strings.Contains(q, "nf4"):
		return 0.56
	case strings.Contains(q, "q5"):
		return 0.69
	case strings.Contains(q, "q6"):
		return 0.81
	case strings.Contains(q, "q8") || strings.Contains(q, "int8") || strings.Contains(q, "fp8"):
		return 1.0
	}

	dt := strings.ToLower(strings.TrimSpace(dtype))
	switch dt {
	case "f32", "float32", "fp32":
		return 4.0
	case "f16", "float16", "fp16", "bf16", "bfloat16":
		return 2.0
	case "f8_e4m3", "f8_e5m2", "fp8", "i8", "int8", "u8":
		return 1.0
	case "i4", "int4", "u4":
		return 0.5
	default:
		return 2.0 // Conservative bf16/fp16 default
	}
}

func detectCompatibleRuntimes(format CheckpointFormat, target string, lookPath func(string) (string, error), goos, goarch string) []RuntimeCandidate {
	var candidates []RuntimeCandidate

	add := func(name, binary string, defaultPort int, args []string, installHint, notes string) {
		binPath, err := lookPath(binary)
		installed := err == nil && strings.TrimSpace(binPath) != ""
		cmdParts := append([]string{binary}, args...)
		candidates = append(candidates, RuntimeCandidate{
			Name:         name,
			Installed:    installed,
			BinaryPath:   binPath,
			DefaultPort:  defaultPort,
			ServeCommand: formatCommandLine(cmdParts),
			ServeArgs:    args,
			InstallHint:  installHint,
			Notes:        notes,
		})
	}

	switch format {
	case FormatGGUF:
		llamaInstall := "brew install llama.cpp  # or build from https://github.com/ggml-org/llama.cpp"
		if goos != "darwin" {
			llamaInstall = "Install llama.cpp from https://github.com/ggml-org/llama.cpp (provides llama-server)"
		}
		add(
			"llama-server",
			"llama-server",
			8080,
			[]string{"-m", target, "--host", "127.0.0.1", "--port", "8080"},
			llamaInstall,
			"Native GGUF OpenAI-compatible server with CPU/Metal/CUDA offload",
		)
		ollamaInstall := "curl -fsSL https://ollama.com/install.sh | sh"
		if goos == "darwin" {
			ollamaInstall = "brew install ollama"
		}
		add(
			"ollama",
			"ollama",
			11434,
			[]string{"serve"},
			ollamaInstall,
			"Create a Modelfile containing 'FROM "+target+"' then run 'ollama create local-model -f Modelfile'",
		)

	default:
		// Safetensors (or unknown Hugging Face directory)
		if goos == "darwin" && goarch == "arm64" {
			add(
				"mlx_lm.server",
				"mlx_lm.server",
				8080,
				[]string{"--model", target, "--host", "127.0.0.1", "--port", "8080"},
				"pip install mlx-lm",
				"Apple Silicon unified-memory OpenAI-compatible server",
			)
		}
		add(
			"vllm",
			"vllm",
			8000,
			[]string{"serve", target, "--host", "127.0.0.1", "--port", "8000"},
			"pip install vllm",
			"High-throughput OpenAI-compatible safetensors serving engine",
		)
		add(
			"sglang",
			"sglang",
			30000,
			[]string{"--model-path", target, "--host", "127.0.0.1", "--port", "30000"},
			`pip install "sglang[all]"`,
			"RadixAttention OpenAI-compatible serving engine (or: python3 -m sglang.launch_server)",
		)
		add(
			"text-generation-inference",
			"text-generation-launcher",
			8080,
			[]string{"--model-id", target, "--hostname", "127.0.0.1", "--port", "8080"},
			"docker run --gpus all -p 8080:80 ghcr.io/huggingface/text-generation-inference:latest --model-id "+target,
			"Hugging Face Text Generation Inference server",
		)
	}

	// Mark the highest-priority installed runtime as Recommended; if none installed, mark the first candidate.
	recommendedIdx := -1
	for i := range candidates {
		if candidates[i].Installed {
			recommendedIdx = i
			break
		}
	}
	if recommendedIdx == -1 && len(candidates) > 0 {
		recommendedIdx = 0
	}
	if recommendedIdx >= 0 {
		candidates[recommendedIdx].Recommended = true
	}

	return candidates
}

// --- Metadata parsing helpers ---

type hfModelConfig struct {
	ModelType             string   `json:"model_type"`
	Architectures         []string `json:"architectures"`
	TorchDType            string   `json:"torch_dtype"`
	DType                 string   `json:"dtype"`
	HiddenSize            int      `json:"hidden_size"`
	NumHiddenLayers       int      `json:"num_hidden_layers"`
	NumAttentionHeads     int      `json:"num_attention_heads"`
	NumKeyValueHeads      int      `json:"num_key_value_heads"`
	MaxPositionEmbeddings int      `json:"max_position_embeddings"`
	MaxSequenceLength     int      `json:"max_sequence_length"`
	QuantizationConfig    *struct {
		QuantMethod string `json:"quant_method"`
		Bits        int    `json:"bits"`
	} `json:"quantization_config"`
}

func (c hfModelConfig) effectiveDType() string {
	if strings.TrimSpace(c.TorchDType) != "" {
		return strings.TrimSpace(c.TorchDType)
	}
	return strings.TrimSpace(c.DType)
}

func (c hfModelConfig) effectiveQuantization() string {
	if c.QuantizationConfig == nil {
		return ""
	}
	method := strings.TrimSpace(c.QuantizationConfig.QuantMethod)
	if method != "" && c.QuantizationConfig.Bits > 0 {
		return fmt.Sprintf("%s-%dbit", method, c.QuantizationConfig.Bits)
	}
	if method != "" {
		return method
	}
	if c.QuantizationConfig.Bits > 0 {
		return fmt.Sprintf("int%d", c.QuantizationConfig.Bits)
	}
	return ""
}

func (c hfModelConfig) effectiveContextLength() int {
	if c.MaxPositionEmbeddings > 0 {
		return c.MaxPositionEmbeddings
	}
	return c.MaxSequenceLength
}

type hfTokenizerConfig struct {
	TokenizerClass string  `json:"tokenizer_class"`
	ChatTemplate   string  `json:"chat_template"`
	ModelMaxLength float64 `json:"model_max_length"`
}

type hfModelCard struct {
	License     string   `yaml:"license"`
	PipelineTag string   `yaml:"pipeline_tag"`
	LibraryName string   `yaml:"library_name"`
	Tags        []string `yaml:"tags"`
}

type hfHubModelResponse struct {
	ID          string   `json:"id"`
	PipelineTag string   `json:"pipeline_tag"`
	LibraryName string   `json:"library_name"`
	Tags        []string `json:"tags"`
	Config      struct {
		Architectures []string `json:"architectures"`
		ModelType     string   `json:"model_type"`
	} `json:"config"`
	Safetensors *struct {
		Parameters map[string]int64 `json:"parameters"`
		Total      int64            `json:"total"`
	} `json:"safetensors"`
	GGUF *struct {
		Total         int64  `json:"total"`
		Architecture  string `json:"architecture"`
		ContextLength int    `json:"context_length"`
	} `json:"gguf"`
	Siblings []struct {
		RFilename string `json:"rfilename"`
		Size      int64  `json:"size"`
		LFS       *struct {
			Size int64 `json:"size"`
		} `json:"lfs"`
	} `json:"siblings"`
}

func parseModelConfigJSON(path string) (hfModelConfig, bool) {
	data, err := readLimitedFile(path, maxMetadataFileBytes)
	if err != nil {
		return hfModelConfig{}, false
	}
	var cfg hfModelConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return hfModelConfig{}, false
	}
	return cfg, true
}

func parseTokenizerConfigJSON(path string) (hfTokenizerConfig, bool) {
	data, err := readLimitedFile(path, maxMetadataFileBytes)
	if err != nil {
		return hfTokenizerConfig{}, false
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return hfTokenizerConfig{}, false
	}
	var cfg hfTokenizerConfig
	if s, ok := raw["tokenizer_class"].(string); ok {
		cfg.TokenizerClass = s
	}
	if ct, ok := raw["chat_template"]; ok && ct != nil {
		switch v := ct.(type) {
		case string:
			cfg.ChatTemplate = v
		default:
			cfg.ChatTemplate = "present"
		}
	}
	if n, ok := raw["model_max_length"].(float64); ok {
		cfg.ModelMaxLength = n
	}
	return cfg, true
}

func parseModelCardFrontmatter(path string) (hfModelCard, bool) {
	data, err := readLimitedFile(path, maxMetadataFileBytes)
	if err != nil {
		return hfModelCard{}, false
	}
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("---")) {
		return hfModelCard{}, false
	}
	rest := trimmed[3:]
	endIdx := bytes.Index(rest, []byte("\n---"))
	if endIdx < 0 {
		return hfModelCard{}, false
	}
	var card hfModelCard
	if err := yaml.Unmarshal(rest[:endIdx], &card); err != nil {
		return hfModelCard{}, false
	}
	return card, true
}

func parseSafetensorsIndex(path string) (int64, bool) {
	data, err := readLimitedFile(path, maxMetadataFileBytes)
	if err != nil {
		return 0, false
	}
	var idx struct {
		Metadata struct {
			TotalSize int64 `json:"total_size"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		return 0, false
	}
	return idx.Metadata.TotalSize, true
}

// parseSafetensorsHeader reads the 8-byte little-endian header length + JSON tensor index
// from a .safetensors file to determine tensor dtype and total parameter count.
func parseSafetensorsHeader(path string) (dtype string, params int64, ok bool) {
	f, err := fileutil.Open(path) //nolint:gosec // G304: user-selected checkpoint file inspection
	if err != nil {
		return "", 0, false
	}
	defer f.Close()

	var headerLen uint64
	if err := binary.Read(f, binary.LittleEndian, &headerLen); err != nil {
		return "", 0, false
	}
	if headerLen == 0 || headerLen > maxSafetensorsHeaderBytes {
		return "", 0, false
	}
	headerBytes := make([]byte, headerLen)
	if _, err := io.ReadFull(f, headerBytes); err != nil {
		return "", 0, false
	}

	var entries map[string]json.RawMessage
	if err := json.Unmarshal(headerBytes, &entries); err != nil {
		return "", 0, false
	}

	var totalParams int64
	dtypeCounts := map[string]int64{}
	for name, raw := range entries {
		if name == "__metadata__" {
			continue
		}
		var tensor struct {
			DType string  `json:"dtype"`
			Shape []int64 `json:"shape"`
		}
		if err := json.Unmarshal(raw, &tensor); err != nil {
			continue
		}
		count := int64(1)
		for _, dim := range tensor.Shape {
			if dim > 0 {
				count *= dim
			}
		}
		if len(tensor.Shape) == 0 {
			count = 0
		}
		totalParams += count
		if tensor.DType != "" {
			dtypeCounts[strings.ToLower(tensor.DType)] += count
		}
	}

	var bestDType string
	var bestCount int64
	for dt, c := range dtypeCounts {
		if c > bestCount {
			bestDType = dt
			bestCount = c
		}
	}
	return bestDType, totalParams, bestDType != "" || totalParams > 0
}

func hasGGUFMagic(path string) bool {
	f, err := fileutil.Open(path) //nolint:gosec // G304: user-selected checkpoint file inspection
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(f, magic); err != nil {
		return false
	}
	return string(magic) == "GGUF"
}

var ggufQuantRe = regexp.MustCompile(`(?i)(IQ[1-4]_[A-Z0-9_]+|Q[2-8]_[0-9A-Z_]+|BF16|FP16|F16|F32)`)

func inferGGUFQuantFromFilename(name string) string {
	m := ggufQuantRe.FindString(name)
	return strings.ToUpper(m)
}

var hubRepoIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)

func normalizeHubRepoID(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~") {
		return "", false
	}
	if strings.HasPrefix(s, "https://huggingface.co/") || strings.HasPrefix(s, "http://huggingface.co/") {
		u, err := url.Parse(s)
		if err != nil {
			return "", false
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 {
			candidate := parts[0] + "/" + parts[1]
			if hubRepoIDRe.MatchString(candidate) {
				return candidate, true
			}
		}
		return "", false
	}
	if hubRepoIDRe.MatchString(s) {
		return s, true
	}
	return "", false
}

func findLocalHFCacheSnapshot(repoID string) string {
	cacheDir := resolveDefaultHFCacheDir()
	if cacheDir == "" {
		return ""
	}
	hubDir := cacheDir
	if filepath.Base(hubDir) != "hub" {
		hubDir = filepath.Join(cacheDir, "hub")
	}
	repoDir := filepath.Join(hubDir, "models--"+strings.ReplaceAll(repoID, "/", "--"), "snapshots")
	entries, err := os.ReadDir(repoDir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			return filepath.Join(repoDir, e.Name())
		}
	}
	return ""
}

func readLimitedFile(path string, maxBytes int64) ([]byte, error) {
	return fileutil.WithOpenedFile(path, func(f *fileutil.File) ([]byte, error) { //nolint:gosec // G304: reads checkpoint metadata files inside user-specified checkpoint folder
		return io.ReadAll(io.LimitReader(f, maxBytes))
	})
}

func formatBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.2f TiB", float64(b)/float64(tib))
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatCommandLine(parts []string) string {
	quoted := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.ContainsAny(p, " \t\"'") {
			quoted = append(quoted, fmt.Sprintf("%q", p))
		} else {
			quoted = append(quoted, p)
		}
	}
	return strings.Join(quoted, " ")
}
