package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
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
}
