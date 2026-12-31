package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestPlan372G09_BrandPrefix(t *testing.T) {
	execName := GetExecutableName()
	require.NotEmpty(t, execName)

	brandPrefix := GetBrandPrefix()
	assert.Equal(t, stripBrandSuffixes(execName), brandPrefix)
	assert.Equal(t, brandPrefix+"_", GetToolPrefix())
	assert.Equal(t, brandPrefix+"_object_list", GetToolName("object_list"))

	prefixed := brandPrefix + " object list"
	assert.Equal(t, prefixed, GetCommandPath("object list"))
	assert.Equal(t, prefixed, GetCommandPath(prefixed))
	assert.Equal(t, "object list", NormalizeCommandPath("  "+prefixed+"  "))
	assert.Equal(t, "other cmd", NormalizeCommandPath("  other cmd  "))
}

func TestPlan372G09_StripBrandSuffixes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "zqk-mcp-ide-adapter", want: "zqk"},
		{in: "zqk-mcp-proxy", want: "zqk"},
		{in: "zqk-mcp-daemon", want: "zqk"},
		{in: "zqk-mcp", want: "zqk"},
		{in: "zqk-community", want: "zqk"},
		{in: "zqk-stable", want: "zqk"},
		{in: "zqk-dev", want: "zqk"},
		{in: "zqk-beta", want: "zqk"},
		{in: "zqk-alpha", want: "zqk"},
		{in: "zqk-rc", want: "zqk"},
		{in: "zqk-admin", want: "zqk-admin"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, stripBrandSuffixes(tc.in))
	}
}

func TestPlan372G09_DeadlockHelpers_Success(t *testing.T) {
	chN := make(chan bool, 2)
	chN <- true
	chN <- true
	waitForNSignals(t, chN, 2, time.Second, "unexpected waitForNSignals timeout")

	ch1 := make(chan bool, 1)
	ch2 := make(chan bool, 1)
	ch1 <- true
	ch2 <- true
	waitForOneFromEach(t, ch1, ch2, time.Second, "unexpected waitForOneFromEach timeout")

	chOne := make(chan bool, 1)
	chOne <- true
	waitForSignal(t, chOne, time.Second, "unexpected waitForSignal timeout")
}

func TestPlan372G09_DeadlockHelpers_Timeout(t *testing.T) {
	cases := []struct {
		name string
		fn   func(sub *testing.T)
	}{
		{
			name: "waitForNSignals",
			fn: func(sub *testing.T) {
				waitForNSignals(sub, make(chan bool), 1, time.Millisecond, "timed out n")
			},
		},
		{
			name: "waitForOneFromEach",
			fn: func(sub *testing.T) {
				waitForOneFromEach(sub, make(chan bool), make(chan bool), time.Millisecond, "timed out pair")
			},
		},
		{
			name: "waitForSignal",
			fn: func(sub *testing.T) {
				waitForSignal(sub, make(chan bool), time.Millisecond, "timed out one")
			},
		},
	}
	for _, tc := range cases {
		done := make(chan struct{})
		goroutinelabels.NewGoroutine("test.mcp.deadlock_timeout", tc.name).StartSimple(func() {
			defer close(done)
			tc.fn(&testing.T{})
		})
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not exit on timeout", tc.name)
		}
	}
}

func TestPlan372G09_PermissionFormatHelpers(t *testing.T) {
	srv := NewServer()
	assert.Equal(t, []string{"read", "write", "delete", "execute"}, srv.getPermissionOperations())

	cfg := &ServerConfig{}
	cfg.MCPServer.Security.PermissionOperations = []string{"audit", "approve"}
	srv.SetConfig(cfg)
	assert.Equal(t, []string{"audit", "approve"}, srv.getPermissionOperations())

	examples := srv.generatePermissionFormatExamples()
	assert.Contains(t, examples, "## Understanding Permission Format")
	assert.Contains(t, examples, "- audit:* - Audit access to all object kinds")
	assert.Contains(t, examples, "- approve:* - Approve access to all object kinds")
	assert.NotNil(t, srv.getObjectKindsForExamples())

	assert.Equal(t, 1, min(1, 5))
	assert.Equal(t, 1, min(5, 1))
	assert.Equal(t, 3, min(3, 3))
	assert.Equal(t, "", capitalizeFirst(""))
	assert.Equal(t, "Read", capitalizeFirst("read"))
	assert.Equal(t, "Audit", capitalizeFirst("Audit"))

	assert.Equal(t, []string{"goal", "req"}, getObjectKindsFrom(
		func() ([]string, error) { return []string{"goal", "req"}, nil },
		func() []string { return nil },
	))
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, getObjectKindsFrom(
		func() ([]string, error) { return nil, errors.New("boom") },
		func() []string { return []string{"a", "b", "c", "d", "e", "f"} },
	))
	assert.Equal(t, []string{"goal"}, getObjectKindsFrom(
		func() ([]string, error) { return nil, errors.New("boom") },
		func() []string { return []string{"goal"} },
	))
	assert.Empty(t, getObjectKindsFrom(
		func() ([]string, error) { return nil, errors.New("boom") },
		func() []string { return nil },
	))
	fallbackEx := generatePermissionFormatExamplesWith([]string{"read"}, nil)
	assert.Contains(t, fallbackEx, "* (all), backlog_item, requirement, test_case, etc.")
}

func TestPlan372G09_TestHomeGuard(t *testing.T) {
	assert.True(t, isMCPTestProcess())

	projectRoot := t.TempDir()
	require.NoError(t, GuardHostGlobalConfigWrite(projectRoot, ""))
	require.NoError(t, GuardHostGlobalConfigWrite(projectRoot, "   "))
	require.NoError(t, GuardHostGlobalConfigWrite(projectRoot, filepath.Join(projectRoot, "sub", "mcp.json")))
	require.NoError(t, GuardHostGlobalConfigWrite("", filepath.Join(t.TempDir(), "mcp.json")))

	outside := filepath.Join(string(filepath.Separator), "nonexistent-g09-guard", "mcp.json")
	err := GuardHostGlobalConfigWrite(projectRoot, outside)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "refusing to write host-global MCP config"))

	existing := t.TempDir()
	assert.NotEmpty(t, resolvePathForContainment(existing))
	assert.NotEmpty(t, resolvePathForContainment(filepath.Join(existing, "a", "b", "c.json")))
	assert.Contains(t, resolvePathForContainment("rel-nonexistent/sub/file.json"), filepath.Join("rel-nonexistent", "sub", "file.json"))

	assert.True(t, isMCPTestProcessWith(false, "/usr/bin/zqk", "1"))
	assert.True(t, isMCPTestProcessWith(false, "/tmp/pkg.test", ""))
	assert.False(t, isMCPTestProcessWith(false, "/usr/bin/zqk", ""))
	require.NoError(t, guardHostGlobalConfigWrite(false, projectRoot, outside))
}

func TestPlan372G09_ProjectContextTool_Invoke(t *testing.T) {
	srv := NewServer()
	RegisterProjectContextTool(srv)

	target := GetToolName("get_project_context")
	var handler ToolHandler
	for _, tool := range srv.ListTools() {
		if tool.Name == target {
			handler = tool.Handler
			break
		}
	}
	require.NotNil(t, handler)

	res, err := handler(context.Background(), map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, res)
	_, ok := res.(*ProjectContext)
	assert.True(t, ok)

	t.Run("empty_project_root_fallback", func(t *testing.T) {
		t.Chdir(t.TempDir())
		res2, err2 := handler(context.Background(), map[string]any{})
		require.NoError(t, err2)
		require.NotNil(t, res2)
	})
}
