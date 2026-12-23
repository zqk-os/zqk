package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedTestCASAccounts(t *testing.T, root string, accounts map[string]string) {
	t.Helper()
	accDir := paths.AccountsDirPath(root)
	require.NoError(t, fileutil.MkdirAll(accDir, paths.DirPerm755))
	mappings := make(map[string]string, len(accounts))
	for id, yamlBody := range accounts {
		hash := strings.ToLower(strings.ReplaceAll(id, "-", "_"))
		mappings[id] = hash
		require.NoError(t, fileutil.WriteFile(filepath.Join(accDir, hash+paths.YAMLExtension), []byte(yamlBody), paths.FilePerm644))
	}
	idxPath := paths.AccountIndexPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(idxPath), paths.DirPerm755))
	idxBytes, err := json.Marshal(map[string]any{"mappings": mappings})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(idxPath, idxBytes, paths.FilePerm644))
}

func TestStdioAccountAuth_HermeticCASBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	seedTestCASAccounts(t, root, map[string]string{
		"ACC-SEEDED-AGENT": strings.Join([]string{
			"id: ACC-SEEDED-AGENT",
			"kind: account",
			"status: active",
			"persona_ref: PER-COMMUNITY-SOFTWARE-ENGINEER",
			"roles:",
			"  - developer",
			"permissions:",
			"  - read:*",
			"  - write:object",
		}, "\n"),
		"ACC-INACTIVE": "id: ACC-INACTIVE\nkind: account\nstatus: draft\n",
		"ACC-REVOKED":  "id: ACC-REVOKED\nkind: account\nstatus: active\nrevoked: true\n",
	})

	server := createIsolatedTestServerWithoutRegistry(t)
	server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: root}

	// Unregistered account fails closed and never falls back to ACC-SYSTEM.
	_, _, err := server.resolveAndVerifyStdioAccount(root, "client-1", "ACC-GHOST", false, map[string]any{}, InitializeParams{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found in project CAS")

	// Inactive and revoked accounts fail closed.
	_, _, err = server.resolveAndVerifyStdioAccount(root, "client-1", "ACC-INACTIVE", false, map[string]any{}, InitializeParams{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not active")

	_, _, err = server.resolveAndVerifyStdioAccount(root, "client-1", "ACC-REVOKED", false, map[string]any{}, InitializeParams{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "revoked")

	// Active seeded account resolves with authoritative roles (client-claimed admin discarded).
	info, resolvedID, err := server.resolveAndVerifyStdioAccount(
		root, "client-1", "ACC-SEEDED-AGENT", false,
		map[string]any{clientInfoRoles: []any{"admin"}},
		InitializeParams{},
	)
	require.NoError(t, err)
	assert.Equal(t, "ACC-SEEDED-AGENT", resolvedID)
	assert.Equal(t, []any{"developer"}, info[clientInfoRoles])

	// extractBoundPersonaFromAccount covers all supported shapes.
	assert.Equal(t, "PER-1", extractBoundPersonaFromAccount(map[string]any{objects.FieldKeyPersonaRef: " PER-1 "}))
	assert.Equal(t, "PER-2", extractBoundPersonaFromAccount(map[string]any{"persona": "PER-2"}))
	assert.Equal(t, "PER-3", extractBoundPersonaFromAccount(map[string]any{"persona_refs": []any{"", "PER-3"}}))
	assert.Equal(t, "PER-4", extractBoundPersonaFromAccount(map[string]any{"persona_refs": []string{" ", "PER-4"}}))
	assert.Empty(t, extractBoundPersonaFromAccount(map[string]any{}))

	// hasAnyWritePermission covers nil, admin, wildcard, write:*, scoped write, and read-only.
	assert.False(t, hasAnyWritePermission(nil))
	assert.True(t, hasAnyWritePermission(&pkgctx.SecurityContext{Roles: []string{"admin"}}))
	assert.True(t, hasAnyWritePermission(&pkgctx.SecurityContext{Permissions: []string{"*"}}))
	assert.True(t, hasAnyWritePermission(&pkgctx.SecurityContext{Permissions: []string{"write:*"}}))
	assert.True(t, hasAnyWritePermission(&pkgctx.SecurityContext{Permissions: []string{"write:object"}}))
	assert.False(t, hasAnyWritePermission(&pkgctx.SecurityContext{Roles: []string{"viewer"}, Permissions: []string{"read:*"}}))
}

func TestDiscoverAdditionalResources_HermeticTempWorkspace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	archDir := filepath.Join(root, paths.ProcessArchitectureDir)
	require.NoError(t, fileutil.MkdirAll(archDir, paths.DirPerm755))

	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "design.md"), []byte("# Architecture Design\nOverview text.\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "spec.yaml"), []byte("name: demo\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "blob.bin"), []byte{0x00, 0x01, 0x02}, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(archDir, "._design.md"), []byte("appledouble"), paths.FilePerm644))

	server := createIsolatedTestServerWithoutRegistry(t)
	server.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: root}

	DiscoverAdditionalResources(server)
	// Second run exercises already-registered duplicate skip path.
	DiscoverAdditionalResources(server)

	server.resourcesMu.RLock()
	resourceCount := len(server.resources)
	server.resourcesMu.RUnlock()
	assert.GreaterOrEqual(t, resourceCount, 1)

	// DefaultMCPConfigYAML produces non-empty valid YAML template.
	assert.Contains(t, DefaultMCPConfigYAML(), "mcp_server")
}

func TestProxyAndSandboxAllowlist_CoverageBoundaries(t *testing.T) {
	t.Parallel()

	// ProxyDaemon setters handle nil receiver and trim whitespace cleanly.
	var nilProxy *ProxyDaemon
	nilProxy.SetProjectRoot("/tmp/ignored")
	nilProxy.SetDaemonToken("ignored")

	proxy := NewProxyDaemon("127.0.0.1:0", nil)
	proxy.SetProjectRoot(" /tmp/zqk-root ")
	proxy.SetDaemonToken(" tok-secret ")
	assert.Equal(t, "tok-secret", proxy.resolveDaemonToken())

	// attachDaemonTokenToInitializeMsg handles blank token, non-JSON, missing caps, and existing token.
	initReq, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": "2025-06-18"},
	})
	require.NoError(t, err)

	assert.Equal(t, initReq, attachDaemonTokenToInitializeMsg(initReq, "   "))
	assert.Equal(t, []byte("not-json"), attachDaemonTokenToInitializeMsg([]byte("not-json"), "tok-1"))

	injected := attachDaemonTokenToInitializeMsg(initReq, "tok-1")
	assert.Contains(t, string(injected), "tok-1")

	// Existing daemon token is not overwritten.
	preserved := attachDaemonTokenToInitializeMsg(injected, "tok-2")
	assert.Contains(t, string(preserved), "tok-1")
	assert.NotContains(t, string(preserved), "tok-2")

	// checkSortSandboxArgs rejects --compress-program forms and allows safe args / post-terminator tokens.
	require.NoError(t, checkSortSandboxArgs([]string{"sort", "-u", "file.txt"}))
	require.NoError(t, checkSortSandboxArgs([]string{"sort", "--", "--compress-program=sh"}))
	require.Error(t, checkSortSandboxArgs([]string{"sort", "--compress-program", "sh"}))
	require.Error(t, checkSortSandboxArgs([]string{"sort", "--compress-program=sh"}))

	// mcpConnectionState.setSessionID handles nil receiver and records session ID.
	var nilState *mcpConnectionState
	nilState.setSessionID("ignored")
	connState := &mcpConnectionState{}
	connState.setSessionID("sess-42")
	assert.Equal(t, "sess-42", connState.sessionID)

	// InstallResult.FailedTargets handles nil receiver and filters only failed targets.
	var nilInstall *InstallResult
	assert.Nil(t, nilInstall.FailedTargets())
	summary := &InstallResult{
		Targets: []InstallTarget{
			{Path: "/tmp/cursor.json", Action: "written"},
			{Path: "/tmp/claude.json", Action: "failed", Detail: "disk full"},
		},
	}
	failed := summary.FailedTargets()
	require.Len(t, failed, 1)
	assert.Equal(t, "/tmp/claude.json", failed[0].Path)
	written := summary.WrittenTargets()
	require.Len(t, written, 1)
	assert.Equal(t, "/tmp/cursor.json", written[0].Path)
}

func TestCoreSurfaceHandlersAndHelpers_HermeticCoverageCushion(t *testing.T) {
	t.Parallel()

	// verifySingleEmailSAN covers empty, matching (case-insensitive), and conflicting SANs.
	require.NoError(t, verifySingleEmailSAN("dev@example.com", nil))
	require.NoError(t, verifySingleEmailSAN("dev@example.com", []string{" ", "DEV@example.com"}))
	require.Error(t, verifySingleEmailSAN("dev@example.com", []string{"other@example.com"}))

	// titleCaseSeparator covers digits, ASCII letters, underscore, punctuation, and non-ASCII runes.
	assert.False(t, titleCaseSeparator('5'))
	assert.False(t, titleCaseSeparator('a'))
	assert.False(t, titleCaseSeparator('Z'))
	assert.False(t, titleCaseSeparator('_'))
	assert.True(t, titleCaseSeparator('-'))
	assert.True(t, titleCaseSeparator(' '))
	assert.False(t, titleCaseSeparator('é'))
	assert.True(t, titleCaseSeparator('—'))

	// coreToolStringSliceArg covers []string, []any, string, blank string, and unsupported types.
	assert.Equal(t, []string{"a", "b"}, coreToolStringSliceArg(map[string]any{"k": []string{" a ", "", "b"}}, "k"))
	assert.Equal(t, []string{"x", "y"}, coreToolStringSliceArg(map[string]any{"k": []any{" x ", 42, " ", "y"}}, "k"))
	assert.Equal(t, []string{"solo"}, coreToolStringSliceArg(map[string]any{"k": " solo "}, "k"))
	assert.Nil(t, coreToolStringSliceArg(map[string]any{"k": "   "}, "k"))
	assert.Nil(t, coreToolStringSliceArg(map[string]any{"k": 123}, "k"))

	// resolveCoreToolProjectRoot, authProjectRoot, and enabledAuthStrategiesOrDefault cover nil and configured states.
	assert.NotEmpty(t, resolveCoreToolProjectRoot(nil))
	server := createIsolatedTestServerWithoutRegistry(t)
	assert.Equal(t, server.GetProjectRoot(), resolveCoreToolProjectRoot(server))
	assert.Equal(t, server.GetProjectRoot(), server.authProjectRoot())
	var nilServer *Server
	assert.Empty(t, nilServer.authProjectRoot())

	defaultStrategies := server.enabledAuthStrategiesOrDefault(context.Background(), "client-default")
	assert.True(t, defaultStrategies[authStrategyKeystore])
	assert.True(t, defaultStrategies[authStrategyUsernamePassword])

	// Core CLI-bridged handlers assemble arguments cleanly and fail fast on pre-canceled context.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := HandleWhatsNext(canceledCtx, server, map[string]any{
		objects.FieldKeyFormat:  "json",
		"skip_measure":          true,
		objects.FieldKeyAgentID: "peer-agent-1",
		"persona_ref":           "PER-COMMUNITY-TPM",
	})
	require.Error(t, err)

	_, err = HandlePrepareContext(canceledCtx, server, map[string]any{
		objects.FieldKeyFormat:      "json",
		"task_id":                   "BLI-1",
		"persona_ref":               "PER-COMMUNITY-SOFTWARE-ENGINEER",
		objects.FieldKeyDescription: "unit test",
		"depth":                     2,
		"tdd":                       true,
		"host":                      "cursor",
	})
	require.Error(t, err)

	_, err = HandleFeedWake(canceledCtx, server, map[string]any{
		"message":               "ping",
		objects.FieldKeyAgentID: "peer-agent-1",
		"to_agent_id":           "peer-agent-2",
		"await_peer_ack":        true,
		"no_wake":               true,
	})
	require.Error(t, err)

	_, err = HandleTestRun(canceledCtx, server, map[string]any{
		"ids":      []string{"TST-1"},
		"all":      true,
		"dry_run":  true,
		"verbose":  true,
		"timeout":  "30s",
		"criteria": []string{"CRIT-1"},
		"batch":    true,
	})
	require.Error(t, err)
}

func TestDoctorPruneAndShutdownLogging_HermeticCoverageCushion(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	assert.Equal(t, filepath.Join(root, ".mcp.json"), doctorConfigPathForHost(root, nodesovereignty.HostClaudeCode))
	assert.Equal(t, filepath.Join(root, ".cursor", "mcp.json"), doctorConfigPathForHost(root, nodesovereignty.HostCursor))
	assert.Equal(t, filepath.Join(root, ".ide", "mcp.json"), doctorConfigPathForHost(root, "ide"))
	assert.Equal(t, filepath.Join(root, ".cline", "mcp_settings.json"), doctorConfigPathForHost(root, "cline"))
	assert.Equal(t, filepath.Join(root, ".roo", "mcp.json"), doctorConfigPathForHost(root, "roo_code"))
	assert.Equal(t, filepath.Join(root, ".mcp.json"), doctorConfigPathForHost(root, "unknown"))

	assert.Equal(t, "claude-code", doctorClientNameForHost(nodesovereignty.HostClaudeCode))
	assert.Equal(t, "cursor", doctorClientNameForHost(nodesovereignty.HostCursor))
	assert.Equal(t, "antigravity", doctorClientNameForHost(nodesovereignty.HostAntigravity))
	assert.Equal(t, "mcp-doctor", doctorClientNameForHost("unknown"))

	_, _, missingChecks, ok := validateDoctorConfigShape(root, nodesovereignty.HostClaudeCode, filepath.Join(root, "missing.json"))
	assert.False(t, ok)
	assert.NotEmpty(t, missingChecks)

	badJSONPath := filepath.Join(root, "bad.json")
	require.NoError(t, fileutil.WriteFile(badJSONPath, []byte("{bad"), paths.FilePerm644))
	_, _, badChecks, ok := validateDoctorConfigShape(root, nodesovereignty.HostClaudeCode, badJSONPath)
	assert.False(t, ok)
	assert.NotEmpty(t, badChecks)

	emptyServersPath := filepath.Join(root, "empty.json")
	require.NoError(t, fileutil.WriteFile(emptyServersPath, []byte(`{"mcpServers":{}}`), paths.FilePerm644))
	_, _, emptyChecks, ok := validateDoctorConfigShape(root, nodesovereignty.HostClaudeCode, emptyServersPath)
	assert.False(t, ok)
	assert.NotEmpty(t, emptyChecks)

	assert.NotEmpty(t, expandSubscribeEventTypes(nil))
	expanded := expandSubscribeEventTypes([]string{
		string(EventTypeTaskWaker),
		string(EventTypeTaskWakerDot),
		string(EventTypeLifecycleEvent),
		string(EventTypeLifecycleEventUnderscore),
	})
	assert.Contains(t, expanded, EventTypeTaskWakerDot)
	assert.Contains(t, expanded, EventTypeTaskWaker)
	assert.Contains(t, expanded, EventTypeLifecycleEventUnderscore)
	assert.Contains(t, expanded, EventTypeLifecycleEvent)

	// SendLogMessage shutdown guards write only to traceWriter and never deadlock.
	server := createIsolatedTestServerWithoutRegistry(t)
	var traceBuf bytes.Buffer
	server.traceWriter = &traceBuf
	server.shutdownCancel()
	require.NoError(t, server.SendLogMessage(LogLevelWarn, "shutdown-ctx-log", map[string]any{"k": "v"}))
	assert.Contains(t, traceBuf.String(), "shutdown-ctx-log")

	server.shutdownFlag.Store(1)
	require.NoError(t, server.SendLogMessage(LogLevelError, "shutdown-flag-log", map[string]any{"k": "v2"}))
	assert.Contains(t, traceBuf.String(), "shutdown-flag-log")
}

func TestPruneConfigAndDoctorHost_HermeticBoundaries(t *testing.T) {
	// Clear host detection env vars so resolveDoctorHost deterministically exercises file probes.
	for _, envKey := range []string{
		"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT",
		"CURSOR_TRACE_ID", "CURSOR_AGENT", "CURSOR_SESSION_ID",
		"ANTIGRAVITY_AGENT", "ANTIGRAVITY_SESSION_ID", "GEMINI_CLI",
	} {
		t.Setenv(envKey, "")
	}

	assert.Equal(t, nodesovereignty.HostCursor, resolveDoctorHost(t.TempDir(), "cursor"))

	claudeRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(claudeRoot, ".mcp.json"), []byte("{}"), paths.FilePerm644))
	assert.Equal(t, nodesovereignty.HostClaudeCode, resolveDoctorHost(claudeRoot, ""))

	cursorRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(cursorRoot, ".cursor"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(cursorRoot, ".cursor", "mcp.json"), []byte("{}"), paths.FilePerm644))
	assert.Equal(t, nodesovereignty.HostCursor, resolveDoctorHost(cursorRoot, ""))
	assert.Equal(t, nodesovereignty.HostClaudeCode, resolveDoctorHost(t.TempDir(), ""))

	root := t.TempDir()
	globalTargets := collectPruneTargets(PruneOptions{Global: true}, root)
	assert.Contains(t, globalTargets, "Gemini (Global)")
	assert.Empty(t, collectPruneTargets(PruneOptions{Global: false, ProjectRoot: "   "}, root))
	assert.NotEmpty(t, collectPruneTargets(PruneOptions{Global: false, ProjectRoot: root}, root))

	emptyCfg := filepath.Join(root, "empty-cfg.json")
	require.NoError(t, fileutil.WriteFile(emptyCfg, []byte("   "), paths.FilePerm644))
	res, pruned, err := pruneConfigFile("empty", emptyCfg, root, true)
	require.NoError(t, err)
	assert.Equal(t, emptyCfg, res.Path)
	assert.Empty(t, pruned)

	badJSONPath := filepath.Join(root, "bad.json")
	require.NoError(t, fileutil.WriteFile(badJSONPath, []byte("{bad"), paths.FilePerm644))
	res, pruned, err = pruneConfigFile("bad", badJSONPath, root, true)
	require.NoError(t, err)
	assert.Equal(t, badJSONPath, res.Path)
	assert.Empty(t, pruned)

	noServersCfg := filepath.Join(root, "no-servers.json")
	require.NoError(t, fileutil.WriteFile(noServersCfg, []byte(`{"other":1}`), paths.FilePerm644))
	res, pruned, err = pruneConfigFile("noservers", noServersCfg, root, true)
	require.NoError(t, err)
	assert.Equal(t, noServersCfg, res.Path)
	assert.Empty(t, pruned)

	badServersCfg := filepath.Join(root, "bad-servers.json")
	require.NoError(t, fileutil.WriteFile(badServersCfg, []byte(`{"mcpServers":[]}`), paths.FilePerm644))
	res, pruned, err = pruneConfigFile("badservers", badServersCfg, root, true)
	require.NoError(t, err)
	assert.Equal(t, badServersCfg, res.Path)
	assert.Empty(t, pruned)

	_, _, err = pruneConfigFile("missing", filepath.Join(root, "does-not-exist.json"), root, true)
	require.Error(t, err)
}

func TestDoctorConfigShapesAndSandboxLexer_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	cases := []struct {
		name   string
		host   string
		body   string
		wantOK bool
	}{
		{
			name:   "no-matching-server-entry",
			host:   nodesovereignty.HostClaudeCode,
			body:   `{"mcpServers":{"other":{"type":"stdio","command":"sh","args":["mcp","serve"]}}}`,
			wantOK: false,
		},
		{
			name:   "prefixed-server-bad-type-empty-command-bad-args",
			host:   nodesovereignty.HostClaudeCode,
			body:   `{"mcpServers":{"zqk-demo":{"type":"http","command":"","args":["bad"]}}}`,
			wantOK: false,
		},
		{
			name:   "cursor-missing-abs-cmd-valid-ide-adapter-args",
			host:   nodesovereignty.HostCursor,
			body:   `{"mcpServers":{"zqk":{"type":"stdio","command":"/nonexistent/zqk-bin","args":["mcp","ide-adapter"]}}}`,
			wantOK: false,
		},
		{
			name:   "cursor-missing-path-cmd-bad-args",
			host:   nodesovereignty.HostCursor,
			body:   `{"mcpServers":{"zqk":{"type":"stdio","command":"zqk_nonexistent_cmd_98765","args":["bad"]}}}`,
			wantOK: false,
		},
		{
			name:   "claude-valid-path-cmd-and-args",
			host:   nodesovereignty.HostClaudeCode,
			body:   `{"mcpServers":{"zqk":{"type":"stdio","command":"sh","args":["mcp","serve"],"env":{"ZQK_PROJECT_ROOT":"` + filepath.ToSlash(root) + `"}}}}`,
			wantOK: true,
		},
	}

	for _, tc := range cases {
		cfgPath := filepath.Join(root, tc.name+".json")
		require.NoError(t, fileutil.WriteFile(cfgPath, []byte(tc.body), paths.FilePerm644))
		_, _, checks, ok := validateDoctorConfigShape(root, tc.host, cfgPath)
		assert.Equal(t, tc.wantOK, ok, tc.name)
		assert.NotEmpty(t, checks, tc.name)
	}

	// Non-strict sandbox lexer branches: trailing escapes, non-special quote escapes, comments, and redirections.
	for _, cmd := range []string{
		`echo "hello\nworld"`,
		`echo "dangling\`,
		`echo dangling\`,
		`echo ok # trailing comment`,
		`echo hi 2>&1`,
	} {
		segs, err := parseSandboxCommand(cmd, false)
		require.NoError(t, err, cmd)
		assert.NotEmpty(t, segs, cmd)
	}

	// Strict sandbox lexer rejects unquoted $, grouping, trailing escapes, and line continuations.
	for _, bad := range []string{
		"echo $HOME",
		"echo (sub)",
		"echo \\\nnext",
		"echo \"\\\nnext\"",
		"echo \"unterminated",
	} {
		_, err := parseSandboxCommand(bad, true)
		require.Error(t, err, bad)
	}
}

func TestRoleCatalogAndEffectiveIdentity_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	// validateRolesAgainstSystem handles empty root, empty role catalog, valid role, and unknown role.
	require.NoError(t, validateRolesAgainstSystem([]string{"developer"}, ""))
	emptyRoot := t.TempDir()
	require.NoError(t, validateRolesAgainstSystem([]string{"developer"}, emptyRoot))

	roleRoot := t.TempDir()
	roleDir := paths.RolesDirPath(roleRoot)
	require.NoError(t, fileutil.MkdirAll(roleDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(roleDir, "rol_dev.yaml"),
		[]byte("id: ROL-DEVELOPER\nkind: role\nrole_id: developer\nstatus: active\n"),
		paths.FilePerm644,
	))
	require.NoError(t, validateRolesAgainstSystem([]string{"developer"}, roleRoot))
	require.Error(t, validateRolesAgainstSystem([]string{"nonexistent_role"}, roleRoot))

	// effectiveClientID resolves connection state override, server fallback, and nil server safely.
	var nilServer *Server
	assert.Empty(t, nilServer.effectiveClientID(context.Background()))

	server := createIsolatedTestServerWithoutRegistry(t)
	server.clientIDMu.Lock()
	server.clientID = "server-default-client"
	server.clientIDMu.Unlock()
	assert.Equal(t, "server-default-client", server.effectiveClientID(context.Background()))

	connState := &mcpConnectionState{}
	connState.setClientID("conn-override-client")
	ctxWithConn := withMCPConnectionState(context.Background(), connState)
	assert.Equal(t, "conn-override-client", server.effectiveClientID(ctxWithConn))

	// isCallerAdmin covers nil, ACC-SYSTEM, admin role, and standard role.
	assert.False(t, isCallerAdmin(nil))
	assert.True(t, isCallerAdmin(&pkgctx.SecurityContext{AccountID: "ACC-SYSTEM"}))
	assert.True(t, isCallerAdmin(&pkgctx.SecurityContext{AccountID: "ACC-USER-1", Roles: []string{"admin"}}))
	assert.False(t, isCallerAdmin(&pkgctx.SecurityContext{AccountID: "ACC-USER-1", Roles: []string{"developer"}}))

	// Active SendLogMessage writes to traceWriter without panicking when no transport is bound.
	var traceBuf bytes.Buffer
	server.traceWriter = &traceBuf
	require.NoError(t, server.SendLogMessage(LogLevelInfo, "active-trace-log", map[string]any{"k": "v"}))
	assert.Contains(t, traceBuf.String(), "active-trace-log")

	// Query index helpers handle nil server/AST gracefully.
	assert.Nil(t, extractQueryTargetKinds(nil))
	assert.NotEmpty(t, defaultQueryIndexKinds())
	assert.NotNil(t, populateQueryIndexFromServer(context.Background(), nil, nil))
	assert.NotNil(t, populateQueryIndexFromServer(context.Background(), server, nil))

	// Permission formatting and strategy-status helpers run hermetically without panicking.
	assert.True(t, server.isStrategyStatusActive("active"))
	assert.False(t, server.isStrategyStatusActive("archived"))
	assert.NotEmpty(t, server.getPermissionOperations())
	assert.NotNil(t, server.getObjectKindsForExamples())
	assert.NotEmpty(t, server.generatePermissionFormatExamples())

	// prepareReinitialization handles first init, multi-client preservation, and single-client reset.
	server.prepareReinitialization()
	server.initialized.Store(true)
	server.multiClient.Store(true)
	server.prepareReinitialization()
	assert.True(t, server.initialized.Load())
	server.multiClient.Store(false)
	server.prepareReinitialization()
	assert.False(t, server.initialized.Load())

	// extractClientInfoWithEnvFallback extracts camelCase accountId, session_id, keystore_key_id, username, oauth_token, and PAT.
	var initParams InitializeParams
	initParams.ClientInfo.Name = "test-client"
	initParams.ClientInfo.Version = "1.0.0"
	initParams.Capabilities = map[string]any{
		"accountId":               "ACC-DEMO",
		objects.FieldKeySessionID: "sess-1",
		"keystore_key_id":         "ks-1",
		objects.FieldKeyUsername:  "alice",
		"oauth_token":             "oauth-tok",
		"personal_access_token":   "pat-tok",
	}
	extracted := extractClientInfoWithEnvFallback(initParams, false)
	assert.Equal(t, "ACC-DEMO", extracted[clientInfoAccountID])
	assert.Equal(t, "sess-1", extracted[clientInfoSessionID])
	assert.Equal(t, "ks-1", extracted[clientInfoKeystoreKeyID])
	assert.Equal(t, "alice", extracted[clientInfoUsername])
	assert.Equal(t, "oauth-tok", extracted[clientInfoOAuthTok])
	assert.Equal(t, "pat-tok", extracted[clientInfoPersonalAccessToken])
}

func TestToolProfilesAndSandboxPaths_HermeticBoundaries(t *testing.T) {
	t.Parallel()

	server := createIsolatedTestServerWithoutRegistry(t)
	require.NoError(t, server.SetToolProfile(""))
	require.Error(t, server.SetToolProfile("nonexistent_profile"))
	require.NoError(t, server.SetToolProfile("minimal"))
	assert.True(t, server.hasExplicitToolProfile())
	assert.Equal(t, "minimal", server.GetToolProfile())
	require.NoError(t, server.SetToolProfile(""))

	sandboxRoot := t.TempDir()
	subDir := filepath.Join(sandboxRoot, "sub")
	require.NoError(t, fileutil.MkdirAll(subDir, paths.DirPerm755))
	require.NoError(t, checkSandboxCommandPaths("ls -la", sandboxRoot, subDir))
	require.Error(t, checkSandboxCommandPaths("ls", sandboxRoot, filepath.Join(sandboxRoot, ".zqk", "credentials")))
	require.Error(t, checkSandboxCommandPaths("ls", sandboxRoot, filepath.Join(sandboxRoot, "..", "outside")))
	require.Error(t, checkSandboxCommandPaths("/bin/ls", sandboxRoot, subDir))
	require.Error(t, checkSandboxCommandPaths("echo \"unterminated", sandboxRoot, subDir))

	_, err := HandleResolveReferences(context.Background(), map[string]any{})
	require.Error(t, err)
	_, err = HandleResolveReferences(context.Background(), map[string]any{"references": []any{}})
	require.Error(t, err)
}
