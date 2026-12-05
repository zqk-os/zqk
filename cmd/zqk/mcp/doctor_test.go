package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	mcppkg "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"gopkg.in/yaml.v3"
)

func TestDoctorCmd_MetadataAndFlags(t *testing.T) {
	cmd := NewDoctorCmd()
	require.NotNil(t, cmd)
	assert.Equal(t, "doctor", cmd.Use)
	for _, flag := range []string{"host", "format", "probes", "probe-timeout", "side-effects"} {
		assert.NotNil(t, cmd.Flags().Lookup(flag), "missing flag --%s", flag)
	}
	assert.Nil(t, cmd.LocalFlags().Lookup("timeout"), "doctor must not define local --timeout that shadows global --timeout")
	assert.NotNil(t, cmd.Flags().ShorthandLookup("f"), "missing shorthand -f")
}

func TestDoctorCmd_ProbeTimeoutDoesNotCollideWithGlobalTimeout(t *testing.T) {
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().Duration("timeout", 0, "Global command timeout")
	doc := NewDoctorCmd()
	root.AddCommand(doc)

	require.NoError(t, doc.ParseFlags([]string{"--timeout", "2m", "--probe-timeout", "5s", "--probes", "30"}))

	globalVal, err := doc.Flags().GetDuration("timeout")
	require.NoError(t, err)
	assert.Equal(t, 2*time.Minute, globalVal)

	probeVal, err := doc.Flags().GetDuration("probe-timeout")
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, probeVal)
}

func TestResolveDoctorContext_DetachesShortAutoDeadlineForProbes30(t *testing.T) {
	root := &cobra.Command{Use: "zqk"}
	root.PersistentFlags().Duration("timeout", 0, "Global command timeout")
	doc := NewDoctorCmd()
	root.AddCommand(doc)

	opts := mcppkg.DoctorOptions{
		Probes:       30,
		ProbesSet:    true,
		ProbeTimeout: 15 * time.Second,
	}

	t.Run("detaches_short_auto_timeout_when_global_timeout_unset", func(t *testing.T) {
		shortParent, shortCancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer shortCancel()
		doc.SetContext(shortParent)

		ctx, cancel := resolveDoctorContext(doc, opts)
		defer cancel()

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		remaining := time.Until(deadline)
		// 30 * 15s + 30s = 480s; must be well above the 12s auto-timeout.
		assert.Greater(t, remaining, 450*time.Second)
	})

	t.Run("honors_explicit_global_timeout", func(t *testing.T) {
		require.NoError(t, doc.ParseFlags([]string{"--timeout", "10s"}))
		explicitParent, explicitCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer explicitCancel()
		doc.SetContext(explicitParent)

		ctx, cancel := resolveDoctorContext(doc, opts)
		defer cancel()

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		parentDeadline, _ := explicitParent.Deadline()
		assert.Equal(t, parentDeadline, deadline)
	})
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

func TestDoctorCmd_YAMLOutputClean(t *testing.T) {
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
	cmd.SetArgs([]string{"--side-effects", "-f", "yaml", "--", "sh", "-c", "true"})

	err := cmd.Execute()
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, yaml.Unmarshal(stdout.Bytes(), &decoded), "stdout must be valid YAML, got: %s", stdout.String())
	assert.Equal(t, true, decoded["ok"])
}

func TestDoctorCmd_UnsupportedFormatFailsClosed(t *testing.T) {
	cmd := NewDoctorCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{"-f", "xml"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported --format")
	assert.Contains(t, err.Error(), "yaml")
}
