package router

import (
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// normalizeKey normalizes a tool or model identifier by trimming and lowercasing.
func normalizeKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// bindHandler registers a handler into a map guarded by a mutex.
func bindHandler[K comparable, V any](mu *sync.RWMutex, m map[K]V, key K, handler V) {
	if any(handler) == nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	m[key] = handler
}

// ModelTier identifies the performance, latency, and capability envelope of an LLM.
type ModelTier string

const (
	// TierFast designates low-latency, high-throughput models.
	TierFast ModelTier = "fast"
	// TierStandard designates balanced general-purpose reasoning models.
	TierStandard ModelTier = "standard"
	// TierHeavy designates deep-reasoning or chain-of-thought models.
	TierHeavy ModelTier = "heavy"
	// TierLocal designates self-hosted or air-gapped models.
	TierLocal ModelTier = "local"
	// TierInherit delegates model selection to the parent host session default.
	TierInherit ModelTier = "inherit"
)

// ModelRoutingSource identifies which precedence layer decided the resolved model routing.
type ModelRoutingSource string

const (
	// RoutingSourceCLIModel indicates an explicit --model CLI flag decided routing.
	RoutingSourceCLIModel ModelRoutingSource = "cli_model"
	// RoutingSourceCLITier indicates an explicit --tier CLI flag decided routing.
	RoutingSourceCLITier ModelRoutingSource = "cli_tier"
	// RoutingSourceTaskField indicates the task or linked backlog_item model_tier field decided routing.
	RoutingSourceTaskField ModelRoutingSource = "task_field"
	// RoutingSourceHeuristic indicates task complexity text heuristics decided routing.
	RoutingSourceHeuristic ModelRoutingSource = "heuristic"
	// RoutingSourcePersonaDefault indicates the persona default tier decided routing.
	RoutingSourcePersonaDefault ModelRoutingSource = "persona_default"
)

// CanonicalModelTiers lists the canonical model_tier vocabulary in deterministic order.
var CanonicalModelTiers = []string{
	string(TierFast),
	string(TierStandard),
	string(TierHeavy),
	string(TierLocal),
	string(TierInherit),
}

// ScopeMode defines the enforcement strictness for tool filesystem and command scopes.
type ScopeMode string

const (
	// ScopeModeStrict rejects any access outside designated workspace roots or write operations in read-only mode.
	ScopeModeStrict ScopeMode = "strict"
	// ScopeModePermissive allows unmanaged paths with telemetry warning.
	ScopeModePermissive ScopeMode = "permissive"
	// ScopeModeReadOnly enforces strictly read-only operations across all tools.
	ScopeModeReadOnly ScopeMode = "read_only"
)

// Standard default durations for adaptive timeout envelopes.
const (
	DefaultFastTimeout     = 15 * time.Second
	DefaultStandardTimeout = 45 * time.Second
	DefaultHeavyTimeout    = 120 * time.Second
	DefaultLocalTimeout    = 180 * time.Second

	DefaultMinTimeout     = 1 * time.Second
	DefaultMaxTimeout     = 600 * time.Second
	DefaultTokenHeadroom  = 10 * time.Millisecond
	DefaultByteHeadroom   = 1 * time.Microsecond
	DefaultTimeoutPadding = 500 * time.Millisecond
)

// Well-known tool names recognized for scope and path inspection.
const (
	ToolReadFile     = "read_file"
	ToolWriteFile    = "write_file"
	ToolEditFile     = "replace_file_content"
	ToolListDir      = "list_dir"
	ToolDeleteFile   = "delete_file"
	ToolRunCommand   = "run_command"
	ToolGenerateCode = "generate_code"
)

// Common argument keys for tool parameter extraction.
const (
	ArgPath         = "path"
	ArgFilePath     = "file_path"
	ArgTargetFile   = "target_file"
	ArgAbsolutePath = "absolute_path"
	ArgCwd          = "cwd"
	ArgCommand      = "command"
)

// Sentinel error definitions for the Universal Gradient Router.
var (
	ErrNilRequest            = errfmt.Errorf("router: model request cannot be nil")
	ErrEmptyModel            = errfmt.Errorf("router: target model name cannot be empty")
	ErrModelNotFound         = errfmt.Errorf("router: no handler registered for model")
	ErrModelTimeout          = errfmt.Errorf("router: model execution exceeded timeout envelope")
	ErrAllTiersFailed        = errfmt.Errorf("router: all gradient fallback tiers failed")
	ErrNilToolCall           = errfmt.Errorf("router: tool call cannot be nil")
	ErrEmptyToolName         = errfmt.Errorf("router: tool name cannot be empty")
	ErrToolNotFound          = errfmt.Errorf("router: tool not registered and passthrough disabled")
	ErrOutOfScope            = errfmt.Errorf("router: target path is outside allowed workspace scope")
	ErrPermissionDenied      = errfmt.Errorf("router: operation denied by tool scope policy")
	ErrPathTraversalDetected = errfmt.Errorf("router: path traversal sequence detected")
	ErrReadOnlyViolation     = errfmt.Errorf("router: write operation prohibited in read-only scope")
	ErrNilHandler            = errfmt.Errorf("router: handler cannot be nil")
	ErrNilRouteRequest       = errfmt.Errorf("router: route request cannot be nil")
)
