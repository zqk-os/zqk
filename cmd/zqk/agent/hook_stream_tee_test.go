package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func readAgentHookStreamEvents(t *testing.T, root string) []observer.StreamEvent {
	t.Helper()
	raw, err := fileutil.ReadFile(paths.ObserverStreamEventsPath(root))
	require.NoError(t, err)

	var out []observer.StreamEvent
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev observer.StreamEvent
		require.NoError(t, json.Unmarshal(line, &ev))
		out = append(out, ev)
	}
	require.NoError(t, scanner.Err())
	return out
}

func TestAgentHooks_StreamTeeDisabledAddsNoDiskIO(t *testing.T) {
	t.Cleanup(observer.CloseDefaultStreamTee)
	t.Setenv("ZQK_STREAM_OBSERVER", "")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_stream_off",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	sec := pkgctx.NewSystemSecurityContext()

	var out bytes.Buffer
	require.NoError(t, runSessionStartHookWithDeps(context.Background(), sec, fs, root, "claude_code", strings.NewReader(`{}`), &out))
	out.Reset()
	require.NoError(t, runPreCommandHookWithDeps(context.Background(), sec, fs, root, "antigravity", strings.NewReader(`{"tool_name":"run_command","command_line":"echo ok","cwd":"`+root+`"}`), &out))
	out.Reset()
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", strings.NewReader(`{"tool_name":"Edit","tool_input":{"file_path":"README.md"},"cwd":"`+root+`"}`), &out))
	out.Reset()
	markerPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, defaultMarkerFilename)
	require.NoError(t, runContinuationHookWithDeps(context.Background(), sec, fs, root, "antigravity", markerPath, "", "", strings.NewReader(`{}`), &out))

	observer.FlushDefaultStreamTee(time.Second)
	assert.False(t, fileutil.Exists(paths.ObserverStreamDirPath(root)))
	assert.False(t, fileutil.Exists(paths.ObserverStreamEventsPath(root)))
}

func TestAgentHooks_StreamTeeOptInAllHostHooksAndRedactsSecrets(t *testing.T) {
	t.Cleanup(observer.CloseDefaultStreamTee)
	t.Setenv("ZQK_STREAM_OBSERVER", "1")

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "hook_stream_on",
		SeedSchemaPlane: true,
	})
	root, fs := proj.Root, proj.FileStorage
	sec := pkgctx.NewSystemSecurityContext()

	bearerSecret := "synthetic-hook-bearer-9911"
	ghPat := "gh" + "p_" + "1234567890abcdefghijklmnopqrstuvwxyz"

	// 1. session_start
	var out bytes.Buffer
	require.NoError(t, runSessionStartHookWithDeps(context.Background(), sec, fs, root, "claude_code", strings.NewReader(`{"session_id":"sess-hook-1"}`), &out))

	// 2. pre_command (with secret in command line; curl is intercepted/denied and still teed + redacted)
	out.Reset()
	cmdPayload := `{"session_id":"sess-hook-1","tool_name":"Bash","tool_input":{"command":"curl -H 'Authorization: Bearer ` + bearerSecret + `' -H 'X-Token: ` + ghPat + `' https://example.com"},"cwd":"` + root + `"}`
	err := runClaudeCodePreCommandHook(context.Background(), root, 0, strings.NewReader(cmdPayload), &out, nil)
	var denyErr *preCommandDenyError
	require.ErrorAs(t, err, &denyErr)

	// 3. pre_edit
	out.Reset()
	editPayload := `{"session_id":"sess-hook-1","tool_name":"Edit","tool_input":{"file_path":"README.md"},"cwd":"` + root + `"}`
	require.NoError(t, runPreEditHookWithDeps(root, "claude_code", strings.NewReader(editPayload), &out))

	// 4. continuation
	out.Reset()
	markerPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, defaultMarkerFilename)
	require.NoError(t, runContinuationHookWithDeps(context.Background(), sec, fs, root, "antigravity", markerPath, "", "", strings.NewReader(`{"session_id":"sess-hook-1"}`), &out))

	observer.FlushDefaultStreamTee(2 * time.Second)
	require.NoError(t, func() error {
		observer.CloseDefaultStreamTee()
		return nil
	}())

	eventsPath := paths.ObserverStreamEventsPath(root)
	info, err := fileutil.Stat(eventsPath)
	require.NoError(t, err)
	assert.Equal(t, paths.FilePerm600, info.Mode().Perm())

	rawBytes, err := fileutil.ReadFile(eventsPath)
	require.NoError(t, err)
	raw := string(rawBytes)
	assert.NotContains(t, raw, bearerSecret)
	assert.NotContains(t, raw, ghPat)
	assert.Contains(t, raw, secretpatterns.RedactedValue)

	events := readAgentHookStreamEvents(t, root)
	require.Len(t, events, 4)
	assert.Equal(t, observer.StreamHookSessionStart, events[0].Hook)
	assert.Equal(t, observer.StreamHookPreCommand, events[1].Hook)
	assert.Equal(t, "deny", events[1].Decision)
	assert.Equal(t, observer.StreamHookPreEdit, events[2].Hook)
	assert.Equal(t, observer.StreamHookContinuation, events[3].Hook)
	for i := range events {
		assert.Equal(t, "sess-hook-1", events[i].SessionID)
		assert.Equal(t, uint64(i+1), events[i].Seq)
	}
}
