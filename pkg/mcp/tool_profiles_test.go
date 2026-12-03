package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestToolProfiles_OrderingAndExclusions(t *testing.T) {
	t.Setenv(zqkenv.MCPProfile().Name(), "")

	secCtx := pkgctx.NewSystemSecurityContext()
	aliasTrue := true

	buildForProfile := func(profile string) []Tool {
		s := NewServer()
		cfg := &ServerConfig{}
		cfg.MCPServer.Tools.AliasMode = &aliasTrue
		cfg.MCPServer.Tools.Profile = profile
		s.SetConfig(cfg)
		s.SetSecurityContext(secCtx)
		s.registerToolsOnly(secCtx)
		return s.ListTools()
	}

	minimalTools := buildForProfile(ToolProfileMinimal)
	kernelTools := buildForProfile(ToolProfileKernel)
	fullTools := buildForProfile(ToolProfileFull)

	require.NotEmpty(t, minimalTools)
	assert.Less(t, len(minimalTools), len(kernelTools),
		"expected minimal (%d) < kernel (%d)", len(minimalTools), len(kernelTools))
	assert.Less(t, len(kernelTools), len(fullTools),
		"expected kernel (%d) < full (%d)", len(kernelTools), len(fullTools))

	minimalNames := make(map[string]bool, len(minimalTools))
	for _, tool := range minimalTools {
		minimalNames[toolSuffixForProfile(tool.Name)] = true
	}

	// Minimal must include required community core tools.
	for _, want := range []string{"system_status", "object_list", "object_get", "request_guidance", "report_blockers"} {
		assert.True(t, minimalNames[want], "minimal profile missing required tool %q", want)
	}

	// Minimal and kernel must exclude host-duplicated file/shell tools and test/diagnostic tools.
	excluded := []string{
		"read_file", "write_file", "read_code", "write_code", "execute_bash",
		"test_echo", "get_tool_metrics", "server_shutdown",
	}
	for _, ex := range excluded {
		assert.False(t, minimalNames[ex], "minimal profile must exclude %q", ex)
	}

	kernelNames := make(map[string]bool, len(kernelTools))
	for _, tool := range kernelTools {
		kernelNames[toolSuffixForProfile(tool.Name)] = true
	}
	for _, ex := range excluded {
		assert.False(t, kernelNames[ex], "kernel profile must exclude %q", ex)
	}

	fullNames := make(map[string]bool, len(fullTools))
	for _, tool := range fullTools {
		fullNames[toolSuffixForProfile(tool.Name)] = true
	}
	for _, ex := range excluded {
		assert.True(t, fullNames[ex], "full profile must include %q", ex)
	}
}

func TestResolveToolProfile_PrecedenceAndValidation(t *testing.T) {
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.Profile = ToolProfileKernel

	// Default when nothing set
	t.Setenv(zqkenv.MCPProfile().Name(), "")
	p, err := ResolveToolProfile("", nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultToolProfile, p)

	// Config wins over default
	p, err = ResolveToolProfile("", cfg)
	require.NoError(t, err)
	assert.Equal(t, ToolProfileKernel, p)

	// Env var wins over config
	t.Setenv(zqkenv.MCPProfile().Name(), ToolProfileFull)
	p, err = ResolveToolProfile("", cfg)
	require.NoError(t, err)
	assert.Equal(t, ToolProfileFull, p)

	// Explicit flag wins over env var
	p, err = ResolveToolProfile(ToolProfileMinimal, cfg)
	require.NoError(t, err)
	assert.Equal(t, ToolProfileMinimal, p)

	// Invalid profile returns error
	_, err = NormalizeToolProfile("bogus")
	require.Error(t, err)

	// Invalid ZQK_MCP_PROFILE env var fails closed with valid profile names listed
	t.Setenv(zqkenv.MCPProfile().Name(), "bogus")
	_, err = ResolveToolProfile("", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), ToolProfileMinimal)
	assert.Contains(t, err.Error(), ToolProfileKernel)
	assert.Contains(t, err.Error(), ToolProfileFull)
}

func newInitializedProfileTestServer(t *testing.T, profile string, allowlist []string) (*Server, string) {
	t.Helper()
	t.Setenv(zqkenv.MCPProfile().Name(), "")

	tmpDir := t.TempDir()
	secCtx := pkgctx.NewSystemSecurityContext()
	aliasTrue := true

	s := NewServer()
	s.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: tmpDir}
	cfg := &ServerConfig{}
	cfg.MCPServer.Tools.AliasMode = &aliasTrue
	cfg.MCPServer.Tools.Profile = profile
	cfg.MCPServer.Tools.Allowlist = allowlist
	s.SetConfig(cfg)
	s.SetSecurityContext(secCtx)
	s.registerToolsOnly(secCtx)
	s.SetInitialized(true)
	return s, tmpDir
}

func callToolsCallJSONRPC(t *testing.T, s *Server, toolName string, args map[string]any) (any, error) {
	t.Helper()
	paramsBytes, err := json.Marshal(ToolCallParams{
		Name:      toolName,
		Arguments: args,
	})
	require.NoError(t, err)
	return s.handleToolsCall(context.Background(), "tools/call", paramsBytes)
}

func TestToolsCall_MinimalProfileRejectsHiddenTools(t *testing.T) {
	s, tmpDir := newInitializedProfileTestServer(t, "", nil)

	bashMarker := filepath.Join(tmpDir, "bash_should_not_exist.txt")
	writeTarget := filepath.Join(tmpDir, "write_should_not_exist.txt")

	cases := []struct {
		name     string
		toolName string
		args     map[string]any
	}{
		{
			name:     "prefixed execute_bash",
			toolName: GetToolName("execute_bash"),
			args:     map[string]any{objects.FieldKeyCommand: "touch " + bashMarker},
		},
		{
			name:     "unprefixed execute_bash",
			toolName: "execute_bash",
			args:     map[string]any{objects.FieldKeyCommand: "touch " + bashMarker},
		},
		{
			name:     "prefixed write_file",
			toolName: GetToolName("write_file"),
			args:     map[string]any{"path": "write_should_not_exist.txt", "content": "pwned"},
		},
		{
			name:     "unprefixed write_file",
			toolName: "write_file",
			args:     map[string]any{"path": "write_should_not_exist.txt", "content": "pwned"},
		},
		{
			name:     "prefixed test_echo",
			toolName: GetToolName("test_echo"),
			args:     map[string]any{"message": "hello"},
		},
		{
			name:     "unprefixed test_echo",
			toolName: "test_echo",
			args:     map[string]any{"message": "hello"},
		},
		{
			name:     "echo alias",
			toolName: "echo",
			args:     map[string]any{"message": "hello"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := callToolsCallJSONRPC(t, s, tc.toolName, tc.args)
			assert.Nil(t, res)
			require.Error(t, err)

			var rpcErr *JSONRPCError
			require.True(t, errors.As(err, &rpcErr), "expected *JSONRPCError, got %T: %v", err, err)
			assert.Equal(t, MethodNotFound, rpcErr.Code)
			assert.Contains(t, rpcErr.Message, "not enabled in MCP tool profile")
		})
	}

	_, statBashErr := os.Stat(bashMarker)
	assert.True(t, os.IsNotExist(statBashErr), "execute_bash must not have executed")
	_, statWriteErr := os.Stat(writeTarget)
	assert.True(t, os.IsNotExist(statWriteErr), "write_file must not have written any file")
}

func TestToolsCall_AllowlistRejectsExcludedTools(t *testing.T) {
	s, _ := newInitializedProfileTestServer(t, ToolProfileMinimal, []string{GetToolName("system_status")})

	// zqk_object_count is allowed by minimal profile, but excluded by explicit allowlist
	res, err := callToolsCallJSONRPC(t, s, GetToolName("object_count"), map[string]any{"kind": "goal"})
	assert.Nil(t, res)
	require.Error(t, err)

	var rpcErr *JSONRPCError
	require.True(t, errors.As(err, &rpcErr), "expected *JSONRPCError, got %T: %v", err, err)
	assert.Equal(t, MethodNotFound, rpcErr.Code)
	assert.Contains(t, rpcErr.Message, "allowlist")

	// zqk_execute_bash is excluded as well
	res, err = callToolsCallJSONRPC(t, s, GetToolName("execute_bash"), map[string]any{objects.FieldKeyCommand: "echo nope"})
	assert.Nil(t, res)
	require.Error(t, err)
	rpcErr = nil
	require.True(t, errors.As(err, &rpcErr))
	assert.Equal(t, MethodNotFound, rpcErr.Code)

	// Allowlisted tool still executes
	res, err = callToolsCallJSONRPC(t, s, GetToolName("system_status"), map[string]any{})
	require.NoError(t, err)
	assert.NotNil(t, res)
}

func TestToolsCall_EnabledToolsSucceedUnderMinimalAndFull(t *testing.T) {
	// Minimal profile allows zqk_system_status
	minServer, _ := newInitializedProfileTestServer(t, ToolProfileMinimal, nil)
	res, err := callToolsCallJSONRPC(t, minServer, GetToolName("system_status"), map[string]any{})
	require.NoError(t, err)
	assert.NotNil(t, res)

	// Full profile allows zqk_test_echo
	fullServer, _ := newInitializedProfileTestServer(t, ToolProfileFull, nil)
	res, err = callToolsCallJSONRPC(t, fullServer, GetToolName("test_echo"), map[string]any{"message": "hello-full"})
	require.NoError(t, err)
	toolRes, ok := res.(ToolCallResult)
	require.True(t, ok, "expected ToolCallResult, got %T", res)
	assert.False(t, toolRes.IsError)
	require.NotEmpty(t, toolRes.Content)
	assert.Contains(t, toolRes.Content[0].Text, "hello-full")
}

func TestValidateToolProfile_InvalidEnvVarFailsClosed(t *testing.T) {
	t.Setenv(zqkenv.MCPProfile().Name(), "bogus")

	s := NewServer()
	_, err := s.ValidateToolProfile()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
	assert.Contains(t, err.Error(), ToolProfileMinimal)
	assert.Contains(t, err.Error(), ToolProfileKernel)
	assert.Contains(t, err.Error(), ToolProfileFull)
}
