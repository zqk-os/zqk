package mcp

import (
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

func wrapVoidLockFn(fn func()) func() error {
	return func() error {
		fn()
		return nil
	}
}

func logUnexpectedLockError(operation string, err error) {
	if err == nil {
		return
	}
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Warn("mcp lock critical section returned unexpected error").
		String("operation", operation).
		WithError(err).
		Log()
}

// runInSystemLock runs fn while holding mu with system-profile lock hold-time telemetry.
// Use for infallible critical sections that read or mutate in-memory state.
func runInSystemLock(mu sync.Locker, operation string, fn func()) {
	logger := logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem))
	logUnexpectedLockError(operation, concurrency.RunInLockWithLogger(mu, operation, logger, wrapVoidLockFn(fn)))
}

// runInSystemRLock runs fn while holding a read lock on mu with system-profile lock hold-time telemetry.
// Use for infallible read-only critical sections.
func runInSystemRLock(mu *sync.RWMutex, operation string, fn func()) {
	logger := logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem))
	logUnexpectedLockError(operation, concurrency.RunInRLockWithLogger(mu, operation, logger, wrapVoidLockFn(fn)))
}

// RegisterTool registers a tool with the server
// Thread-safe for concurrent registration
// Updates the immutable cache atomically for lock-free reads
func (s *Server) RegisterTool(name, description string, inputSchema any, handler ToolHandler) {
	runInSystemLock(&s.toolsMu, LockNameMcpServerRegisterTool, func() {
		s.tools[name] = Tool{
			Name:        name,
			Description: description,
			InputSchema: inputSchema,
			Handler:     handler, // Store handler for direct invocation
		}
		// Update immutable cache atomically (lock-free reads)
		s.toolsCache.Store(mapValues(s.tools))
	})

	if s.mcpMetrics != nil {
		s.mcpMetrics.RegisterUncalledToolMetrics(name)
	}
}

// RegisterPrompt registers a prompt template with the server
// Thread-safe for concurrent registration
// Updates the immutable cache atomically for lock-free reads
func (s *Server) RegisterPrompt(name, description string, arguments []PromptArgument) {
	runInSystemLock(&s.promptsMu, LockNameMcpServerRegisterPrompt, func() {
		s.prompts[name] = Prompt{
			Name:        name,
			Description: description,
			Arguments:   arguments,
		}
		// Update immutable cache atomically (lock-free reads)
		s.promptsCache.Store(mapValues(s.prompts))
	})
}

func (s *Server) registerResourceEntry(lockName string, res Resource) {
	runInSystemLock(&s.resourcesMu, lockName, func() {
		s.resources[res.URI] = res
		// Update immutable cache atomically (lock-free reads)
		s.resourcesCache.Store(mapValues(s.resources))
	})
}

// RegisterResource registers a resource with the server
// Thread-safe for concurrent registration
// Updates the immutable cache atomically for lock-free reads
func (s *Server) RegisterResource(uri, name, description, mimeType string) {
	s.registerResourceEntry(LockNameMcpServerRegisterResource, Resource{
		URI:         uri,
		Name:        name,
		Description: description,
		MimeType:    mimeType,
	})
}

// RegisterResourceWithMetadata registers a resource with additional metadata
// Thread-safe for concurrent registration
// Updates the immutable cache atomically for lock-free reads
func (s *Server) RegisterResourceWithMetadata(uri, name, description, mimeType, category, priority string, tags []string, metadata map[string]string) {
	s.registerResourceEntry(LockNameMcpServerRegisterResourceMetadata, Resource{
		URI:         uri,
		Name:        name,
		Description: description,
		MimeType:    mimeType,
		Category:    category,
		Priority:    priority,
		Tags:        tags,
		Metadata:    metadata,
	})
}

// ListTools returns all registered tools (for testing and inspection)
// Lock-free: uses immutable cached slice for zero-copy reads
func (s *Server) ListTools() []Tool {
	if cached := s.toolsCache.Load(); cached != nil {
		return cached.([]Tool)
	}
	// Fallback: cache not initialized yet, build it (shouldn't happen in normal operation)
	var tools []Tool
	runInSystemRLock(&s.toolsMu, LockNameMcpServerListToolsFallback, func() {
		tools = mapValues(s.tools)
	})
	s.toolsCache.Store(tools)
	return tools
}

// ApplyToolsAllowlist removes any registered tool whose name is not in allowlist.
// When allowlist is non-empty, only these tool names remain exposed (e.g. for IDE's tool limit).
// When allowlist is empty, this is a no-op.
func (s *Server) ApplyToolsAllowlist(allowlist []string) {
	if len(allowlist) == 0 {
		return
	}
	s.toolsAllowlistApplied.Store(true)
	allowedSet := make(map[string]bool, len(allowlist))
	for _, name := range allowlist {
		allowedSet[name] = true
	}
	runInSystemLock(&s.toolsMu, LockNameMcpServerApplyToolsAllowlist, func() {
		for name := range s.tools {
			if !allowedSet[name] {
				delete(s.tools, name)
			}
		}
		s.toolsCache.Store(mapValues(s.tools))
	})
}

// getToolCount returns the number of registered tools (lock-free)
func (s *Server) getToolCount() int {
	if cached := s.toolsCache.Load(); cached != nil {
		return len(cached.([]Tool))
	}
	// Fallback: cache not initialized yet
	var count int
	runInSystemRLock(&s.toolsMu, LockNameMcpServerGetToolCountFallback, func() {
		count = len(s.tools)
	})
	return count
}

// getResourceCount returns the number of registered resources (lock-free)
func (s *Server) getResourceCount() int {
	if cached := s.resourcesCache.Load(); cached != nil {
		return len(cached.([]Resource))
	}
	var count int
	runInSystemRLock(&s.resourcesMu, LockNameMcpServerGetResourceCountFallback, func() {
		count = len(s.resources)
	})
	return count
}

// ListPrompts returns all registered prompts (for testing and inspection)
// Lock-free: uses immutable cached slice for zero-copy reads
func (s *Server) ListPrompts() []Prompt {
	if cached := s.promptsCache.Load(); cached != nil {
		return cached.([]Prompt)
	}
	// Fallback: cache not initialized yet, build it (shouldn't happen in normal operation)
	var prompts []Prompt
	runInSystemRLock(&s.promptsMu, LockNameMcpServerListPromptsFallback, func() {
		prompts = mapValues(s.prompts)
	})
	s.promptsCache.Store(prompts)
	return prompts
}

// getPromptCount returns the number of registered prompts (lock-free)
func (s *Server) getPromptCount() int {
	if cached := s.promptsCache.Load(); cached != nil {
		return len(cached.([]Prompt))
	}
	// Fallback: cache not initialized yet
	var count int
	runInSystemRLock(&s.promptsMu, LockNameMcpServerGetPromptCountFallback, func() {
		count = len(s.prompts)
	})
	return count
}

// hasNativeToolHandler reports whether name is already registered with an in-process
// handler (native built-in tool), so CLI-derived registrations must not overwrite it.
func (s *Server) hasNativeToolHandler(name string) bool {
	var native bool
	runInSystemRLock(&s.toolsMu, LockNameMcpServerHasNativeToolHandler, func() {
		tool, exists := s.tools[name]
		native = exists && tool.Handler != nil
	})
	return native
}
