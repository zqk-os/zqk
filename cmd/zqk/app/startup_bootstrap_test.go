package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStartupBootstrap_StaticFloorInvariant(t *testing.T) {
	fset := token.NewFileSet()

	appEntries, err := filepath.Glob("*.go")
	require.NoError(t, err)
	require.NotEmpty(t, appEntries)

	rootInitCount := 0
	totalAppInitCount := 0
	rootPrewarmCalls := 0
	bootstrapGatedPrewarmCalls := 0
	bootstrapUngatedPrewarmCalls := 0

	for _, filePath := range appEntries {
		if strings.HasSuffix(filePath, "_test.go") {
			continue
		}
		parsed, parseErr := parser.ParseFile(fset, filePath, nil, 0)
		require.NoError(t, parseErr, "parse %s", filePath)

		initCount := countInitFuncs(parsed)
		totalAppInitCount += initCount
		if filepath.Base(filePath) == "root.go" {
			rootInitCount = initCount
			rootPrewarmCalls = countSelectorCalls(parsed, "PrewarmGlobalsForProjectRoot")
		}
		if filepath.Base(filePath) == "startup_bootstrap.go" {
			bootstrapGatedPrewarmCalls, bootstrapUngatedPrewarmCalls = inspectPrewarmGating(parsed)
		}
	}

	assert.LessOrEqual(t, rootInitCount, 1, "cmd/zqk/app/root.go must declare at most one minimal func init()")
	assert.LessOrEqual(t, totalAppInitCount, 1, "non-test cmd/zqk/app/*.go must declare at most one func init() total")
	assert.Zero(t, rootPrewarmCalls, "cmd/zqk/app/root.go must not call PrewarmGlobalsForProjectRoot directly")
	assert.Equal(t, 1, bootstrapGatedPrewarmCalls, "startup_bootstrap.go must gate PrewarmGlobalsForProjectRoot behind ShouldPrewarmGlobals")
	assert.Zero(t, bootstrapUngatedPrewarmCalls, "startup_bootstrap.go must not have ungated PrewarmGlobalsForProjectRoot calls")

	// Verify exactly one canonical debug.SetMemoryLimit call across non-test cmd/zqk/**/*.go.
	var memoryLimitSites []string
	walkErr := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		parsed, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		if calls := countSelectorCalls(parsed, "SetMemoryLimit"); calls > 0 {
			for range calls {
				memoryLimitSites = append(memoryLimitSites, filepath.ToSlash(path))
			}
		}
		return nil
	})
	require.NoError(t, walkErr)
	require.Len(t, memoryLimitSites, 1, "expected exactly one canonical SetMemoryLimit call under cmd/zqk/, found: %v", memoryLimitSites)
	assert.True(t, strings.HasSuffix(memoryLimitSites[0], "/app/root.go") || memoryLimitSites[0] == "app/root.go",
		"canonical SetMemoryLimit must live in cmd/zqk/app/root.go, found: %s", memoryLimitSites[0])
}

func TestStartupBootstrap_OperationalProof(t *testing.T) {
	// Concurrent idempotent bootstrap under -race.
	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		goroutinelabels.NewGoroutine("startup_bootstrap_test", "concurrent EnsureAppBootstrapped worker").StartSimple(func() {
			defer wg.Done()
			EnsureAppBootstrapped()
		})
	}
	wg.Wait()

	require.NotNil(t, rootCmd.PersistentFlags().Lookup("context"))
	require.NotNil(t, rootCmd.PersistentFlags().Lookup("format"))
	require.NotNil(t, rootCmd.PersistentFlags().Lookup("timeout"))
	require.NotNil(t, rootCmd.PersistentPreRunE)
	require.NotNil(t, rootCmd.PersistentPostRunE)
	require.NotNil(t, cli.OnStorageCreated)

	emptyEnv := func(string) string { return "" }
	eagerEnv := func(key string) string {
		if key == eagerPrewarmEnvKey {
			return "1"
		}
		return ""
	}
	eagerTrueEnv := func(key string) string {
		if key == eagerPrewarmEnvKey {
			return "true"
		}
		return ""
	}
	mcpSubprocessEnv := func(key string) string {
		if key == "ZQK_MCP_ACCOUNT_ID" {
			return "acc-mcp-worker"
		}
		return ""
	}

	// Long-lived modes and explicit opt-in return true.
	longLivedCases := []struct {
		name string
		args []string
		env  func(string) string
	}{
		{name: "daemon start", args: []string{"daemon", "start"}, env: emptyEnv},
		{name: "daemon run", args: []string{"daemon", "run"}, env: emptyEnv},
		{name: "daemon overseer", args: []string{"daemon", "overseer"}, env: emptyEnv},
		{name: "daemon supervise", args: []string{"daemon", "supervise"}, env: emptyEnv},
		{name: "mcp serve", args: []string{"mcp", "serve"}, env: emptyEnv},
		{name: "mcp serve with leading flags", args: []string{"--context", "mcp", "mcp", "serve"}, env: emptyEnv},
		{name: "scheduler start", args: []string{"scheduler", "start"}, env: emptyEnv},
		{name: "scheduler daemon", args: []string{"scheduler", "daemon"}, env: emptyEnv},
		{name: "scheduler serve", args: []string{"scheduler", "serve"}, env: emptyEnv},
		{name: "observer start", args: []string{"observer", "start"}, env: emptyEnv},
		{name: "observer watch", args: []string{"observer", "watch"}, env: emptyEnv},
		{name: "observer daemon", args: []string{"observer", "daemon"}, env: emptyEnv},
		{name: "agent cap wait", args: []string{"agent", "cap", "wait"}, env: emptyEnv},
		{name: "ui", args: []string{"ui"}, env: emptyEnv},
		{name: "tui", args: []string{"tui"}, env: emptyEnv},
		{name: "explicit opt-in 1", args: []string{"object", "list"}, env: eagerEnv},
		{name: "explicit opt-in true", args: []string{"version"}, env: eagerTrueEnv},
	}
	for _, tc := range longLivedCases {
		t.Run("prewarm_true_"+tc.name, func(t *testing.T) {
			assert.True(t, ShouldPrewarmGlobals(tc.args, tc.env))
		})
	}

	// Short-lived CLI commands (including MCP tool subprocesses) return false.
	shortLivedCases := []struct {
		name string
		args []string
		env  func(string) string
	}{
		{name: "version", args: []string{"version"}, env: emptyEnv},
		{name: "help", args: []string{"help"}, env: emptyEnv},
		{name: "object get", args: []string{"object", "get", "OBJ-1"}, env: emptyEnv},
		{name: "object list", args: []string{"object", "list"}, env: emptyEnv},
		{name: "object create", args: []string{"object", "create", "backlog_item"}, env: emptyEnv},
		{name: "workflow whats-next", args: []string{"workflow", "whats-next"}, env: emptyEnv},
		{name: "grep", args: []string{"grep", "EnsureAppBootstrapped"}, env: emptyEnv},
		{name: "system check", args: []string{"system", "check"}, env: emptyEnv},
		{name: "feed", args: []string{"feed", "tail"}, env: emptyEnv},
		{name: "new", args: []string{"new", "goal"}, env: emptyEnv},
		{name: "daemon status", args: []string{"daemon", "status"}, env: emptyEnv},
		{name: "daemon start help", args: []string{"daemon", "start", "--help"}, env: emptyEnv},
		{name: "mcp tool subprocess", args: []string{"object", "get", "OBJ-1"}, env: mcpSubprocessEnv},
	}
	for _, tc := range shortLivedCases {
		t.Run("prewarm_false_"+tc.name, func(t *testing.T) {
			assert.False(t, ShouldPrewarmGlobals(tc.args, tc.env))
		})
	}
}

func TestStartupBootstrap_NegativeAdversarialBoundary(t *testing.T) {
	// Malformed config/zqk.yaml in an isolated temp dir must never panic and must fall back cleanly.
	tmpRoot := t.TempDir()
	cfgPath := filepath.Join(tmpRoot, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(":::not: [valid: yaml\n\t\x00")))

	require.NotPanics(t, func() {
		execName, productName, ns := loadBrandConfigFromProjectRoot(tmpRoot, "zqk")
		assert.Equal(t, "zqk", execName)
		assert.Empty(t, productName)
		assert.Equal(t, "zqk", ns)
	})

	// Empty project root and empty default executable never panic and preserve safe defaults.
	require.NotPanics(t, func() {
		execName, productName, ns := loadBrandConfigFromProjectRoot("", "")
		assert.Equal(t, defaultExecutableName, execName)
		assert.Empty(t, productName)
		assert.Equal(t, defaultExecutableName, ns)
	})

	// Empty projectRoot in synchronous kind mapper init never panics.
	require.NotPanics(t, func() {
		objects.InitializeKindMapperForProjectRoot("")
	})

	// Nil/empty args and nil envLookup never panic and return false.
	require.NotPanics(t, func() {
		assert.False(t, ShouldPrewarmGlobals(nil, nil))
		assert.False(t, ShouldPrewarmGlobals([]string{}, nil))
		assert.False(t, ShouldPrewarmGlobals([]string{"", "   "}, nil))
		assert.False(t, ShouldPrewarmGlobals([]string{"--", "daemon", "start"}, nil))
	})

	// Canonical 300 MiB soft memory limit invariant remains intact.
	assert.Equal(t, int64(300*1024*1024), debug.SetMemoryLimit(-1))
}

func countInitFuncs(file *ast.File) int {
	count := 0
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name != nil && fn.Name.Name == "init" {
			count++
		}
	}
	return count
}

func countSelectorCalls(node ast.Node, selName string) int {
	count := 0
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if ok && sel.Sel != nil && sel.Sel.Name == selName {
			count++
		}
		return true
	})
	return count
}

func inspectPrewarmGating(file *ast.File) (gated, ungated int) {
	var walk func(node ast.Node, insidePrewarmGate bool)
	walk = func(node ast.Node, insidePrewarmGate bool) {
		if node == nil {
			return
		}
		if ifStmt, ok := node.(*ast.IfStmt); ok {
			condCallsGate := containsIdentCall(ifStmt.Cond, "ShouldPrewarmGlobals")
			walk(ifStmt.Init, insidePrewarmGate)
			walk(ifStmt.Cond, insidePrewarmGate)
			walk(ifStmt.Body, insidePrewarmGate || condCallsGate)
			walk(ifStmt.Else, insidePrewarmGate)
			return
		}
		if call, ok := node.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil && sel.Sel.Name == "PrewarmGlobalsForProjectRoot" {
				if insidePrewarmGate {
					gated++
				} else {
					ungated++
				}
			}
		}
		ast.Inspect(node, func(child ast.Node) bool {
			if child == nil || child == node {
				return true
			}
			walk(child, insidePrewarmGate)
			return false
		})
	}
	walk(file, false)
	return gated, ungated
}

func containsIdentCall(node ast.Node, funcName string) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if ident, ok := call.Fun.(*ast.Ident); ok && ident.Name == funcName {
			found = true
			return false
		}
		return true
	})
	return found
}
