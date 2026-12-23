package logging

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
)

var (
	globalRouter            *LogRouter
	globalRouterInitialized bool
	globalRouterProjectRoot string
	globalRouterInitMu      sync.Mutex
	globalRouterMu          sync.RWMutex
)

// InitializeGlobalRouter initializes the global log router with file destinations
// This should be called early in application startup (e.g., in root command init)
// If projectRoot is empty, file logging will be skipped
// formatter determines the log file format and extension:
//   - JSONFormatter -> log-events-{profile}.json
//   - TextFormatter -> log-events-{profile}.log
//   - CompactFormatter -> log-events-{profile}.log
//
// profile is included in the filename to separate logs by profile (e.g., mcp, human, system)
// fileLevel is the minimum level written to the log file (e.g. InfoLevel for info and above).
// Typically from project config logging.level (debug|info|warn|error); default InfoLevel.
func InitializeGlobalRouter(projectRoot string, formatter Formatter, profile string, fileLevel LogLevel) error {
	globalRouterInitMu.Lock()
	defer globalRouterInitMu.Unlock()

	globalRouterMu.RLock()
	alreadyInitialized := globalRouterInitialized
	globalRouterMu.RUnlock()
	if alreadyInitialized {
		return nil
	}

	router := NewLogRouter()

	// Determine log file path based on formatter type and profile
	// Include profile in filename to separate logs by profile
	// Special case: MCP profile uses dedicated trace log location
	var logFilePath string
	profile = strutil.OrDefault(profile, "default")

	// MCP profile uses dedicated trace log location (matches logging_decision_context.go)
	// JSON logs go to .json file, plain text trace logs go to .log file
	when.When(func() bool { return profile == "mcp" }).Then(func() {
		logFilePath = filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPLogsDir, "mcp-trace.json")
	}).OrElseWhen(func() bool { _, ok := formatter.(*JSONFormatter); return ok }).Then(func() {
		logFilePath = filepath.Join(paths.ProjectDataDir, paths.LogsDir, fmt.Sprintf("log-events-%s.json", profile))
	}).OrElse(func() {
		logFilePath = filepath.Join(paths.ProjectDataDir, paths.LogsDir, fmt.Sprintf("log-events-%s.log", profile))
	}).Run()

	if projectRoot == emptyValue {
		// Skip file logging if projectRoot is empty (as documented)
		globalRouterMu.Lock()
		globalRouter = router
		globalRouterInitialized = true
		globalRouterProjectRoot = emptyValue
		globalRouterMu.Unlock()
		return nil
	}

	// Resolve relative paths relative to project root
	// Absolute paths (starting with /) are used as-is
	resolvedPath := logFilePath
	if !filepath.IsAbs(logFilePath) {
		resolvedPath = filepath.Join(projectRoot, logFilePath)
	}

	// Create directory if needed
	if err := fileutil.EnsureDir(filepath.Dir(resolvedPath)); err != nil {
		return errfmt.Newf("failed to create log directory").Wrap(err)
	}

	// Add file destination with the specified formatter and configured level (from config or default InfoLevel)
	// Use default rolling policy (size-based, 10MB, 5 files) to prevent unbounded growth
	defaultPolicy := DefaultRollingPolicy()
	if err := router.AddFileDestinationWithPolicy("file", resolvedPath, fileLevel, formatter, &defaultPolicy); err != nil {
		return errfmt.Newf("failed to add file destination").Wrap(err)
	}

	globalRouterMu.Lock()
	globalRouter = router
	globalRouterInitialized = true
	globalRouterProjectRoot = filepath.Clean(projectRoot)
	globalRouterMu.Unlock()

	return nil
}

// GlobalRouterProjectRoot returns the cleaned project root bound to the initialized
// global file router, or empty string when no project root is bound.
func GlobalRouterProjectRoot() string {
	globalRouterMu.RLock()
	defer globalRouterMu.RUnlock()
	return globalRouterProjectRoot
}

// GetGlobalRouter returns the global log router
// Lazy-initializes with a default router if not yet initialized (or after CloseGlobalRouter)
// Never returns nil
func GetGlobalRouter() *LogRouter {
	globalRouterMu.RLock()
	router := globalRouter
	globalRouterMu.RUnlock()
	if router != nil {
		return router
	}

	// Slow path: lazy init or re-init after Close
	globalRouterMu.Lock()
	if globalRouter == nil {
		globalRouter = NewLogRouter()
	}
	router = globalRouter
	globalRouterMu.Unlock()
	return router
}

func closeGlobalRouterIf(match func(projectRoot string) bool) error {
	globalRouterInitMu.Lock()
	defer globalRouterInitMu.Unlock()

	globalRouterMu.Lock()
	if globalRouter == nil || (match != nil && !match(globalRouterProjectRoot)) {
		globalRouterMu.Unlock()
		return nil
	}
	router := globalRouter
	globalRouter = nil
	globalRouterInitialized = false
	globalRouterProjectRoot = emptyValue
	globalRouterMu.Unlock()

	return router.Close()
}

// CloseGlobalRouter closes all destinations in the global router and resets
// initialization state so subsequent callers can re-initialize cleanly.
func CloseGlobalRouter() error {
	return closeGlobalRouterIf(nil)
}

// CloseGlobalRouterForProjectRoot flushes and closes the global router only if its
// file destination was initialized for projectRoot, leaving other roots untouched.
func CloseGlobalRouterForProjectRoot(projectRoot string) error {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == emptyValue {
		return nil
	}
	target := filepath.Clean(trimmed)
	return closeGlobalRouterIf(func(activeRoot string) bool {
		return activeRoot != emptyValue && activeRoot == target
	})
}
