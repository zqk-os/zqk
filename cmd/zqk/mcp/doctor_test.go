package mcp

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestDoctorCmd_MetadataAndFlags(t *testing.T) {
	cmd := NewDoctorCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "doctor", cmd.Use)
	for _, flag := range []string{"host", "format", "probes", "timeout", "side-effects"} {
		assert.NotNil(t, cmd.Flags().Lookup(flag), "missing flag --%s", flag)
	}
	assert.NotNil(t, cmd.Flags().ShorthandLookup("f"), "missing shorthand -f")
}

func TestDoctorCmd_JSONOutputClean(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test runs on unix")
	}
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	fakeBin := filepath.Join(projectRoot, "bin", brand.ExecutableName())
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(fakeBin), paths.DirPerm755))
	script := `#!/bin/sh
read l1
read l2
read l3
printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"cli-test","version":"1.0"}}}\n'
printf '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"t1"}]}}\n'
`
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte(script), 0o755))

	cfgDoc := map[string]any{
		"mcpServers": map[string]any{
			brand.ExecutableName(): map[string]any{
				"type":    "stdio",
				"command": fakeBin,
				"args":    []string{"mcp", "serve"},
				"env": map[string]any{
					zqkenv.ProjectRoot().Name(): projectRoot,
				},
			},
		},
	}
	b, err := json.MarshalIndent(cfgDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(projectRoot, ".mcp.json"), b))

	cmd := NewDoctorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--host", "claude_code", "-f", "json", "--probes", "2"})

	err = cmd.Execute()
	require.NoError(t, err)

	var report mcppkg.DoctorReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report), "stdout must be clean JSON, got: %s", stdout.String())
	assert.True(t, report.OK)
	assert.Equal(t, "claude_code", report.Host)
	assert.Len(t, report.Probes, 2)
}

func TestDoctorCmd_SideEffectsCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh-based test runs on unix")
	}
	projectRoot := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)

	cmd := NewDoctorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"--side-effects", "-f", "json", "--", "sh", "-c", "true"})

	err := cmd.Execute()
	require.NoError(t, err)

	var report mcppkg.DoctorReport
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	assert.True(t, report.OK)
	require.NotNil(t, report.SideEffects)
	assert.True(t, report.SideEffects.OK)
}
