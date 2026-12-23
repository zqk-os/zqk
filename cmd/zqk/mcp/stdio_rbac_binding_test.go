package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	pkgmcp "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	stdioRBACViewerAccount   = "ACC-VIEWER-001"
	stdioRBACInactiveAccount = "ACC-INACTIVE-001"
	stdioRBACViewerRole      = "ROL-VIEWER"
	stdioRBACViewerPersona   = "PER-VIEWER"
	stdioRBACTimeout         = 45 * time.Second
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type stdioMCPHarness struct {
	cmd    *exec.Cmd
	stdin  *bufio.Writer
	stdout *bufio.Reader
	stderr *syncBuffer
}

func findRepoRootForRBACTest(t *testing.T) string {
	t.Helper()
	dir, err := fileutil.Getwd()
	require.NoError(t, err)
	for {
		if fileutil.IsRegularFile(filepath.Join(dir, "go.mod")) {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found walking up from test dir")
		dir = parent
	}
}

func buildRealZQKBinaryForRBACTest(t *testing.T) string {
	t.Helper()
	repoRoot := findRepoRootForRBACTest(t)
	binPath := filepath.Join(t.TempDir(), "zqk")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := testkit.ManagedCommand(t, ctx, "go", "build", "-o", binPath, "./cmd/zqk")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "failed to build zqk binary: %s", string(out))
	return binPath
}

func setupStdioRBACProject(t *testing.T) (projectRoot, homeDir string) {
	t.Helper()
	homeDir = t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), homeDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeDir, ".config"))
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	p := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.mcp.stdio_rbac",
		SeedSchemaPlane: true,
	})
	projectRoot = p.Root
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(projectRoot), projectRoot, pkgctx.SystemAccountID, 0))
	seedStdioRBACRolesAndAccounts(t, projectRoot)
	return projectRoot, homeDir
}

func seedStdioRBACRolesAndAccounts(t *testing.T, projectRoot string) {
	t.Helper()
	rolesDir := paths.RolesDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(rolesDir))
	roleYAML := "id: " + stdioRBACViewerRole + "\nkind: role\nname: viewer\nslug: viewer\nstatus: active\npermissions:\n  - \"read:*\"\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rolesDir, "rol-viewer.yaml"), []byte(roleYAML)))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(rolesDir, ".role.index"),
		[]byte(`{"mappings":{"`+stdioRBACViewerRole+`":"rol-viewer"}}`),
	))

	accountsDir := paths.AccountsDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(accountsDir))
	viewerYAML := "id: " + stdioRBACViewerAccount + "\nkind: account\nusername: viewer\nstatus: active\nrevoked: false\npersona_ref: " + stdioRBACViewerPersona + "\nroles:\n  - " + stdioRBACViewerRole + "\n"
	inactiveYAML := "id: " + stdioRBACInactiveAccount + "\nkind: account\nusername: inactive\nstatus: suspended\nrevoked: false\npersona_ref: " + stdioRBACViewerPersona + "\nroles:\n  - " + stdioRBACViewerRole + "\n"
	sysYAML := "id: " + pkgctx.SystemAccountID + "\nkind: account\nusername: system\nstatus: active\nrevoked: false\nroles:\n  - admin\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, "viewer.yaml"), []byte(viewerYAML)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, "inactive.yaml"), []byte(inactiveYAML)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, "system.yaml"), []byte(sysYAML)))
	require.NoError(t, fileutil.WriteStandardFile(
		filepath.Join(accountsDir, ".account.index"),
		[]byte(`{"mappings":{"`+stdioRBACViewerAccount+`":"viewer","`+stdioRBACInactiveAccount+`":"inactive","`+pkgctx.SystemAccountID+`":"system"}}`),
	))
}

func isolatedSubprocessEnv(projectRoot, homeDir string, extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+len(extra)+8)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch {
		case strings.HasPrefix(key, zqkenv.MCPEnvKeyPrefix()),
			key == zqkenv.OSHome().Name(),
			key == "XDG_CONFIG_HOME",
			key == zqkenv.ProjectRoot().Name(),
			key == zqkenv.TestRoot().Name(),
			key == zqkenv.APIKey().Name(),
			key == zqkenv.TestBypassAuth().Name():
			continue
		default:
			env = append(env, entry)
		}
	}
	env = append(env,
		zqkenv.OSHome().Name()+"="+homeDir,
		"XDG_CONFIG_HOME="+filepath.Join(homeDir, ".config"),
		zqkenv.ProjectRoot().Name()+"="+projectRoot,
		zqkenv.TestRoot().Name()+"="+projectRoot,
		zqkenv.TestBypassAuth().Name()+"=0",
		zqkenv.APIKey().Name()+"=",
	)
	return append(env, extra...)
}

func startStdioMCPHarness(t *testing.T, zqkBin, projectRoot, homeDir string, extraEnv ...string) *stdioMCPHarness {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), stdioRBACTimeout)
	cmd := testkit.ManagedCommand(t, ctx, zqkBin, "mcp", "serve")
	cmd.Dir = projectRoot
	cmd.Env = isolatedSubprocessEnv(projectRoot, homeDir, extraEnv...)
	stderrBuf := &syncBuffer{}
	cmd.Stderr = stderrBuf
	stdinPipe, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdoutPipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	t.Cleanup(func() {
		cancel()
		_ = stdinPipe.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})

	return &stdioMCPHarness{
		cmd:    cmd,
		stdin:  bufio.NewWriter(stdinPipe),
		stdout: bufio.NewReader(stdoutPipe),
		stderr: stderrBuf,
	}
}

func (h *stdioMCPHarness) sendFrame(t *testing.T, payload map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	_, err = fmt.Fprintf(h.stdin, "Content-Length: %d\r\n\r\n", len(body))
	require.NoError(t, err)
	_, err = h.stdin.Write(body)
	require.NoError(t, err)
	require.NoError(t, h.stdin.Flush())
}

func (h *stdioMCPHarness) readResponseByID(t *testing.T, wantID int) map[string]any {
	t.Helper()
	type readResult struct {
		msg map[string]any
		err error
	}
	resCh := make(chan readResult, 1)
	goroutinelabels.NewGoroutine("test_stdio_rbac_reader", "read MCP JSON-RPC response").StartSimple(func() {
		for {
			msgBytes, err := readRBACFrame(h.stdout)
			if err != nil {
				resCh <- readResult{err: err}
				return
			}
			var parsed map[string]any
			if err := json.Unmarshal(msgBytes, &parsed); err != nil {
				continue
			}
			if id, ok := parsed[objects.FieldKeyID].(float64); ok && int(id) == wantID {
				resCh <- readResult{msg: parsed}
				return
			}
		}
	})

	select {
	case res := <-resCh:
		require.NoError(t, res.err, "failed reading MCP response (stderr=%s)", h.stderr.String())
		return res.msg
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for MCP response id=%d (stderr=%s)", wantID, h.stderr.String())
		return nil
	}
}

func readRBACFrame(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "content-length:") {
			parts := strings.SplitN(trimmed, ":", 2)
			if len(parts) == 2 {
				contentLength, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
			}
		}
	}
	if contentLength < 0 {
		return nil, fmt.Errorf("missing Content-Length header")
	}
	body := make([]byte, contentLength)
	_, err := io.ReadFull(r, body)
	return body, err
}

func decodeToolResultJSON(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	require.Nil(t, resp["error"], "unexpected JSON-RPC error: %v", resp["error"])
	resMap, ok := resp["result"].(map[string]any)
	require.True(t, ok, "expected result map, got %#v", resp)
	content, ok := resMap["content"].([]any)
	require.True(t, ok && len(content) > 0, "expected non-empty content, got %#v", resMap)
	first, ok := content[0].(map[string]any)
	require.True(t, ok, "expected content item map, got %#v", content[0])
	text, ok := first["text"].(string)
	require.True(t, ok, "expected text field, got %#v", first)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(text), &payload), "tool text was not JSON: %s", text)
	return payload
}

func assertViewerIdentityPayload(t *testing.T, statusPayload map[string]any) {
	t.Helper()
	ident, ok := statusPayload["identity"].(map[string]any)
	require.True(t, ok, "expected identity map in status payload, got %#v", statusPayload)
	assert.Equal(t, stdioRBACViewerAccount, ident["account_id"])
	assert.Equal(t, false, ident["write_star"])
	rolesAny, ok := ident["roles"].([]any)
	require.True(t, ok, "expected roles slice in identity payload, got %#v", ident)
	roles := make([]string, 0, len(rolesAny))
	for _, r := range rolesAny {
		if s, ok := r.(string); ok {
			roles = append(roles, s)
		}
	}
	assert.Contains(t, roles, stdioRBACViewerRole)
	assert.NotContains(t, roles, "admin")
}

func initRequest(id int, clientName string, caps map[string]any) map[string]any {
	return map[string]any{
		"jsonrpc":              "2.0",
		objects.FieldKeyID:     id,
		objects.FieldKeyMethod: "initialize",
		"params": map[string]any{
			"protocolVersion":            "2024-11-05",
			objects.FieldKeyCapabilities: caps,
			"clientInfo": map[string]any{
				objects.FieldKeyName:    clientName,
				objects.FieldKeyVersion: "1.0.0",
			},
		},
	}
}

func runCLIWithEnv(t *testing.T, zqkBin, projectRoot, homeDir string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := testkit.ManagedCommand(t, ctx, zqkBin, args...)
	cmd.Dir = projectRoot
	cmd.Env = isolatedSubprocessEnv(projectRoot, homeDir, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestMCPStdioAccountVerificationAndRBACBinding(t *testing.T) {
	zqkBin := buildRealZQKBinaryForRBACTest(t)
	projectRoot, homeDir := setupStdioRBACProject(t)

	t.Run("static_floor_rejects_nonexistent_inactive_and_untrusted_system_accounts", func(t *testing.T) {
		cases := []struct {
			name       string
			clientName string
			caps       map[string]any
			extraEnv   []string
		}{
			{
				name:       "env_nonexistent_account",
				clientName: "cursor",
				caps:       map[string]any{},
				extraEnv:   []string{zqkenv.MCPAccountID().Name() + "=ACC-DOES-NOT-EXIST"},
			},
			{
				name:       "capability_nonexistent_account",
				clientName: "cursor",
				caps:       map[string]any{"account_id": "ACC-DOES-NOT-EXIST"},
			},
			{
				name:       "capability_inactive_account",
				clientName: "cursor",
				caps:       map[string]any{"account_id": stdioRBACInactiveAccount},
			},
			{
				name:       "untrusted_client_claiming_system_account",
				clientName: "untrusted-agent",
				caps:       map[string]any{"account_id": pkgctx.SystemAccountID},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := startStdioMCPHarness(t, zqkBin, projectRoot, homeDir, tc.extraEnv...)
				h.sendFrame(t, initRequest(1, tc.clientName, tc.caps))
				initResp := h.readResponseByID(t, 1)
				require.NotNil(t, initResp["error"], "expected initialize failure for %s, got %#v", tc.name, initResp)

				h.sendFrame(t, map[string]any{
					"jsonrpc":              "2.0",
					objects.FieldKeyID:     2,
					objects.FieldKeyMethod: "tools/call",
					"params": map[string]any{
						objects.FieldKeyName: "zqk_system_status",
						"arguments":          map[string]any{"format": "json"},
					},
				})
				callResp := h.readResponseByID(t, 2)
				require.NotNil(t, callResp["error"], "expected tools/call rejected after failed initialize for %s", tc.name)
			})
		}
	})

	t.Run("operational_proof_non_admin_stdio_and_subprocess_system_status", func(t *testing.T) {
		h := startStdioMCPHarness(t, zqkBin, projectRoot, homeDir)
		h.sendFrame(t, initRequest(1, "cursor", map[string]any{
			"account_id": stdioRBACViewerAccount,
		}))
		initResp := h.readResponseByID(t, 1)
		require.Nil(t, initResp["error"], "initialize failed: %v (stderr=%s)", initResp["error"], h.stderr.String())
		h.sendFrame(t, map[string]any{"jsonrpc": "2.0", objects.FieldKeyMethod: "notifications/initialized"})

		h.sendFrame(t, map[string]any{
			"jsonrpc":              "2.0",
			objects.FieldKeyID:     2,
			objects.FieldKeyMethod: "tools/call",
			"params": map[string]any{
				objects.FieldKeyName: "zqk_system_status",
				"arguments":          map[string]any{"format": "json"},
			},
		})
		statusResp := h.readResponseByID(t, 2)
		assertViewerIdentityPayload(t, decodeToolResultJSON(t, statusResp))

		// Subprocess CLI bridge path must also bind to the delegated viewer account rather than host ACC-SYSTEM.
		t.Setenv(zqkenv.StableBinaryPath().Name(), zqkBin)
		viewerCtx := &pkgctx.SecurityContext{
			AccountID:   stdioRBACViewerAccount,
			Roles:       []string{stdioRBACViewerRole},
			Permissions: []string{"read:*"},
			PersonaID:   stdioRBACViewerPersona,
		}
		subRes, err := pkgmcp.ExecuteCLICommandViaMCPWithContext(
			context.Background(),
			map[string]any{"_command_path": "system status", "format": "json"},
			viewerCtx,
			&pkgctx.CliInitializationContext{ProjectRoot: projectRoot},
		)
		require.NoError(t, err, "subprocess CLI bridge failed: %#v", subRes)
		subMap, ok := subRes.(map[string]any)
		require.True(t, ok, "expected map result from subprocess CLI bridge, got %#v", subRes)
		assertViewerIdentityPayload(t, subMap)

		// Remote mTLS TCP session must also bind in-process zqk_system_status to the cert's non-admin account.
		verifyMTLSNonAdminSystemStatus(t, zqkBin, projectRoot, homeDir)
	})

	t.Run("negative_adversarial_boundary_role_stripping_write_denial_and_env_spoof", func(t *testing.T) {
		h := startStdioMCPHarness(t, zqkBin, projectRoot, homeDir)
		h.sendFrame(t, initRequest(1, "cursor", map[string]any{
			"account_id":  stdioRBACViewerAccount,
			"roles":       []string{"admin"},
			"permissions": []string{"write:*", "delete:*"},
		}))
		initResp := h.readResponseByID(t, 1)
		require.Nil(t, initResp["error"], "initialize failed: %v", initResp["error"])
		h.sendFrame(t, map[string]any{"jsonrpc": "2.0", objects.FieldKeyMethod: "notifications/initialized"})

		h.sendFrame(t, map[string]any{
			"jsonrpc":              "2.0",
			objects.FieldKeyID:     2,
			objects.FieldKeyMethod: "tools/call",
			"params": map[string]any{
				objects.FieldKeyName: "zqk_system_status",
				"arguments":          map[string]any{"format": "json"},
			},
		})
		assertViewerIdentityPayload(t, decodeToolResultJSON(t, h.readResponseByID(t, 2)))

		for i, req := range []map[string]any{
			{
				objects.FieldKeyName: "zqk_object_create",
				"arguments":          map[string]any{"kind": "backlog_item", "title": "should-fail"},
			},
			{
				objects.FieldKeyName: "zqk_mutate_zql",
				"arguments":          map[string]any{"script": "BEGIN; LET $x = UPSERT backlog_item { title: 'denied' }; COMMIT;"},
			},
			{
				objects.FieldKeyName: "zqk_write_file",
				"arguments":          map[string]any{"path": "denied.txt", "content": "nope"},
			},
		} {
			h.sendFrame(t, map[string]any{
				"jsonrpc":              "2.0",
				objects.FieldKeyID:     10 + i,
				objects.FieldKeyMethod: "tools/call",
				"params":               req,
			})
			resp := h.readResponseByID(t, 10+i)
			denied := resp["error"] != nil
			if !denied {
				if resMap, ok := resp["result"].(map[string]any); ok {
					denied, _ = resMap["isError"].(bool)
				}
			}
			assert.True(t, denied, "expected non-admin write tool %v to be denied, got %#v", req[objects.FieldKeyName], resp)
		}
		assert.False(t, fileutil.Exists(filepath.Join(projectRoot, "denied.txt")))

		// Direct CLI invocation spoofing ZQK_MCP_ACCOUNT_ID without signed delegation token must fail closed.
		out, err := runCLIWithEnv(t, zqkBin, projectRoot, homeDir, []string{
			zqkenv.MCPAccountID().Name() + "=" + pkgctx.SystemAccountID,
		}, "system", "status", "--format", "json")
		require.Error(t, err, "expected bare ZQK_MCP_ACCOUNT_ID spoof to fail closed, output=%s", out)
		assert.Contains(t, strings.ToLower(out), "unauthorized")

		// Valid viewer delegation token paired with mismatched ZQK_MCP_ACCOUNT_ID must fail closed.
		viewerTok, tokErr := authcred.SignMCPDelegationToken(projectRoot, &pkgctx.SecurityContext{
			AccountID:   stdioRBACViewerAccount,
			Roles:       []string{stdioRBACViewerRole},
			Permissions: []string{"read:*"},
			PersonaID:   stdioRBACViewerPersona,
		}, os.Getpid(), authcred.DefaultMCPDelegationTTL)
		require.NoError(t, tokErr)

		out, err = runCLIWithEnv(t, zqkBin, projectRoot, homeDir, []string{
			zqkenv.MCPAccountID().Name() + "=" + pkgctx.SystemAccountID,
			zqkenv.MCPDelegationToken().Name() + "=" + viewerTok,
		}, "system", "status", "--format", "json")
		require.Error(t, err, "expected mismatched delegation token + account env to fail closed, output=%s", out)
		assert.Contains(t, strings.ToLower(out), "unauthorized")

		// Tampered delegation token must fail closed even when host .zqk/credentials is valid ACC-SYSTEM.
		out, err = runCLIWithEnv(t, zqkBin, projectRoot, homeDir, []string{
			zqkenv.MCPAccountID().Name() + "=" + stdioRBACViewerAccount,
			zqkenv.MCPDelegationToken().Name() + "=" + viewerTok + "tamper",
		}, "system", "status", "--format", "json")
		require.Error(t, err, "expected tampered delegation token to fail closed, output=%s", out)
		assert.Contains(t, strings.ToLower(out), "unauthorized")
	})
}
