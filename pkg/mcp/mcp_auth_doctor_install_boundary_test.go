package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type panicTransport struct{}

func (panicTransport) ReadMessage(*bufio.Reader) ([]byte, *MessageFormat, error) {
	panic("transport read panic")
}

func (panicTransport) WriteMessage(*bufio.Writer, []byte, *MessageFormat) error {
	return errors.New("transport write boom")
}

type authDocTimeoutManager struct {
	ctxs []context.Context
	idx  int
}

func (m *authDocTimeoutManager) GetServerContext() context.Context {
	if m.idx < len(m.ctxs) {
		c := m.ctxs[m.idx]
		m.idx++
		return c
	}
	return m.ctxs[len(m.ctxs)-1]
}

func (m *authDocTimeoutManager) ResetTimeout() {}

func TestServerHandlersAuth_SessionAndKeystoreBoundaries(t *testing.T) {
	root := t.TempDir()
	if err := fileutil.EnsureDir(datacell.ProcessPrimaryDir(root)); err != nil {
		t.Fatalf("mkdir process: %v", err)
	}
	srv := NewServer()
	srv.SetProjectRoot(root)

	// Legacy session fallback in updateAuthenticationSession + directory open error.
	legacyDir := datacell.CellCASPrimaryDir(root, "mcp_sessions")
	if err := fileutil.EnsureDir(legacyDir); err != nil {
		t.Fatalf("mkdir legacy sessions: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(legacyDir, "MCP-LEGACY.yaml"), []byte("id: MCP-LEGACY\n")); err != nil {
		t.Fatalf("write legacy session: %v", err)
	}
	secCtx := &pkgctx.SecurityContext{AccountID: "ACC-1", Roles: []string{"admin"}, Permissions: []string{"write:*"}}
	if err := srv.updateAuthenticationSession(context.Background(), "MCP-LEGACY", secCtx, nil); err != nil {
		t.Fatalf("expected legacy session update success, got %v", err)
	}
	stateDir := mcpSessionsDir(root)
	if err := fileutil.EnsureDir(filepath.Join(stateDir, "MCP-DIR.yaml")); err != nil {
		t.Fatalf("mkdir dir session: %v", err)
	}
	if err := srv.updateAuthenticationSession(context.Background(), "MCP-DIR", secCtx, nil); err == nil {
		t.Fatal("expected open error when session file is a directory")
	}

	// Empty projectRoot in validateCredentialsAndResolveAccount + capabilities password + api_key extraction.
	srvNoRoot := NewServer()
	if _, _, _, err := srvNoRoot.validateCredentialsAndResolveAccount(context.Background(), map[string]any{}); err == nil {
		t.Fatal("expected project root not available error")
	}
	if got := extractPresentedAPIKey(map[string]any{"api_key": "k1"}); got != "k1" {
		t.Fatalf("expected api_key k1, got %q", got)
	}
	if _, _, _, err := srv.validateCredentialsAndResolveAccount(context.Background(), map[string]any{"username": "nobody"}, InitializeParams{
		Capabilities: map[string]any{"password": "pw"},
	}); err == nil {
		t.Fatal("expected invalid username/password error")
	}

	// isKeystoreEntryExpired boundaries.
	now := time.Now().UTC()
	if isKeystoreEntryExpired(map[string]any{objects.FieldKeyExpiresAt: "   "}, now) {
		t.Fatal("expected blank expires_at not expired")
	}
	if isKeystoreEntryExpired(map[string]any{objects.FieldKeyExpiresAt: "not-a-timestamp"}, now) {
		t.Fatal("expected unparseable expires_at not expired")
	}
	if !isKeystoreEntryExpired(map[string]any{objects.FieldKeyExpiresAt: now.Add(-time.Hour)}, now) {
		t.Fatal("expected past time.Time expired")
	}
}

func TestServerHandlersAuth_KeystoreVerificationBoundaries(t *testing.T) {
	root := t.TempDir()
	srv := NewServer()
	now := time.Now().UTC()
	hash, err := bcrypt.GenerateFromPassword([]byte("goodpw"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, _, _, err := srv.verifyKeystorePasswordEntry(map[string]any{}, "K1", "", root); err == nil {
		t.Fatal("expected empty password proof error")
	}
	if _, _, _, err := srv.verifyKeystorePasswordEntry(map[string]any{}, "K1", "pw", root); err == nil {
		t.Fatal("expected missing hash error")
	}
	if _, _, _, err := srv.verifyKeystorePasswordEntry(map[string]any{objects.FieldKeyCredentialHash: string(hash)}, "K1", "wrong", root); err == nil {
		t.Fatal("expected wrong password error")
	}
	if _, _, _, err := srv.verifyKeystoreAPIKeyEntry(map[string]any{}, "K1", "", root); err == nil {
		t.Fatal("expected empty api key proof error")
	}
	if _, _, _, err := srv.verifyKeystoreAPIKeyEntry(map[string]any{}, "K1", "raw", root); err == nil {
		t.Fatal("expected missing api key hash error")
	}
	if _, _, _, err := srv.finalizeKeystoreEntryAuth(map[string]any{"revoked": true}, "K1", root); err == nil {
		t.Fatal("expected revoked error")
	}
	if _, _, _, err := srv.finalizeKeystoreEntryAuth(map[string]any{"status": "suspended"}, "K1", root); err == nil {
		t.Fatal("expected inactive error")
	}
	if _, _, _, err := srv.finalizeKeystoreEntryAuth(map[string]any{objects.FieldKeyExpiresAt: now.Add(-time.Hour)}, "K1", root); err == nil {
		t.Fatal("expected expired error")
	}
	if _, _, _, err := srv.finalizeKeystoreEntryAuth(map[string]any{}, "K1", root); err == nil {
		t.Fatal("expected missing account_id error")
	}
}

func TestServerHandlersAuth_CASKeystoreUpdateBoundaries(t *testing.T) {
	root := t.TempDir()
	entriesDir := authcred.KeystoreEntriesDirPath(root)
	if err := fileutil.EnsureDir(entriesDir); err != nil {
		t.Fatalf("mkdir keystore_entries: %v", err)
	}
	sum := sha256.Sum256([]byte("cas-entry"))
	casHex := hex.EncodeToString(sum[:])
	casFile := filepath.Join(entriesDir, casHex+".yaml")
	if err := fileutil.WriteStandardFile(casFile, []byte("id: KEY-CAS-1\nkind: keystore_entry\nkey_type: api_key\naccount_id: ACC-1\nstatus: active\n")); err != nil {
		t.Fatalf("write cas keystore entry: %v", err)
	}
	authcred.InvalidateKeystore(root)

	srv := NewServer()
	if err := srv.updateKeystoreEntry("", root, nil); err == nil {
		t.Fatal("expected missing key_id error")
	}
	// With nil storageProvider, immutable CAS blob returns nil without mutating blob.
	if err := srv.updateKeystoreEntry("KEY-CAS-1", root, map[string]any{"last_used_at": "now"}); err != nil {
		t.Fatalf("expected nil on immutable CAS without storageProvider, got %v", err)
	}
	// With storageProvider returning Read error, nil entry, and Update error.
	srv.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return nil, errors.New("read boom")
		},
	}
	if err := srv.updateKeystoreEntry("KEY-CAS-1", root, map[string]any{"k": "v"}); err == nil {
		t.Fatal("expected storage read error")
	}
	srv.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return nil, nil
		},
	}
	if err := srv.updateKeystoreEntry("KEY-CAS-1", root, map[string]any{"k": "v"}); err == nil {
		t.Fatal("expected empty entry error")
	}
	srv.storageProvider = &boundaryStubStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{"id": "KEY-CAS-1"}, nil
		},
		updateFn: func(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
			return errors.New("update boom")
		},
	}
	if err := srv.updateKeystoreEntry("KEY-CAS-1", root, map[string]any{"k": "v"}); err == nil {
		t.Fatal("expected storage update error")
	}
	if isCASContentHashFilename("short") || isCASContentHashFilename(strings.Repeat("Z", 64)) || !isCASContentHashFilename(casHex) {
		t.Fatal("unexpected isCASContentHashFilename behavior")
	}
}

func TestDoctorAndInstall_BoundaryPaths(t *testing.T) {
	root := t.TempDir()
	// SideEffects with empty command returns error.
	if _, err := RunDoctor(context.Background(), DoctorOptions{ProjectRoot: root, SideEffects: true}); err == nil {
		t.Fatal("expected error for --side-effects without command")
	}
	// Invalid config with ProbesSet=false hits default probe count + skipped check.
	rep, err := RunDoctor(context.Background(), DoctorOptions{
		ProjectRoot: root,
		HomeDir:     t.TempDir(),
		Host:        nodesovereignty.HostClaudeCode,
	})
	if err != nil || rep.OK {
		t.Fatalf("expected failed doctor report for missing config, got rep=%+v err=%v", rep, err)
	}

	// validateClaudeHooksSettings invalid JSON and empty hooks.
	claudeDir := filepath.Join(root, ".claude")
	if err := fileutil.EnsureDir(claudeDir); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if err := fileutil.WriteStandardFile(settingsPath, []byte("{bad-json")); err != nil {
		t.Fatalf("write bad settings: %v", err)
	}
	if chk, ok := validateClaudeHooksSettings(claudeDir, doctorStatusFail, true); ok || chk.Status != doctorStatusFail {
		t.Fatalf("expected invalid json fail, got %+v ok=%v", chk, ok)
	}
	if err := fileutil.WriteStandardFile(settingsPath, []byte(`{"hooks":{}}`)); err != nil {
		t.Fatalf("write empty hooks: %v", err)
	}
	if chk, ok := validateClaudeHooksSettings(claudeDir, doctorStatusFail, true); ok || chk.Status != doctorStatusFail {
		t.Fatalf("expected empty hooks fail, got %+v ok=%v", chk, ok)
	}

	// doctor helper switch branches.
	for _, host := range []string{"ide", "cline", "roo_code", "other"} {
		_ = doctorConfigPathForHost(root, host)
		_ = doctorClientNameForHost(host)
	}
	_ = doctorClientNameForHost(nodesovereignty.HostAntigravity)
	if chk := validateDoctorCommand(root, "zqk", "nonexistent-portable-shell-xyz", true); chk.Status != doctorStatusFail {
		t.Fatalf("expected portable shell missing fail, got %+v", chk)
	}

	// Install vendor mapping + InstallForVendors + readExistingMCPConfig boundaries.
	mapped := mapVendorIDsToAdapterVendors([]string{"claude", "ide", "cursor", "cline", "roo", "zed", "continue", "aider", "windsurf", "gemini"})
	if len(mapped) < 8 {
		t.Fatalf("expected >=8 mapped vendors, got %v", mapped)
	}
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	if res, err := InstallProjectForVendors(root, []string{"unknown_vendor"}, true, logger); err != nil || len(res.Targets) != 0 {
		t.Fatalf("expected empty result for unknown vendor, got %+v err=%v", res, err)
	}
	if res, err := InstallProjectForVendors(root, []string{"cursor", "aider"}, true, logger); err != nil || len(res.Targets) == 0 {
		t.Fatalf("expected dryRun targets, got %+v err=%v", res, err)
	}
	// readExistingMCPConfig: empty file, corrupt JSON, mismatched mcpServers schema.
	emptyCfg := filepath.Join(root, "empty.json")
	if err := fileutil.WriteStandardFile(emptyCfg, []byte("   ")); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if raw, _, err := readExistingMCPConfig("Cursor", emptyCfg); err != nil || raw != nil {
		t.Fatalf("expected nil raw on empty file, got %v err=%v", raw, err)
	}
	badSchemaCfg := filepath.Join(root, "bad-schema.json")
	if err := fileutil.WriteStandardFile(badSchemaCfg, []byte(`{"mcpServers":123}`)); err != nil {
		t.Fatalf("write bad schema: %v", err)
	}
	if raw, cfg, err := readExistingMCPConfig("Cursor", badSchemaCfg); err != nil || raw == nil || cfg.MCPServers == nil {
		t.Fatalf("expected tolerated schema variance, got raw=%v cfg=%+v err=%v", raw, cfg, err)
	}
}

func TestSandboxAllowlistCLIBridgeAndCoordinator_BoundaryPaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, "keystore")); err != nil {
		t.Fatalf("mkdir .zqk/keystore: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(root, paths.ProjectDataDir, "keystore", "auditor.priv"), []byte("A=1")); err != nil {
		t.Fatalf("write keystore file: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(root, paths.ProjectDataDir), filepath.Join(root, "zqk-link")); err != nil {
		t.Fatalf("symlink .zqk: %v", err)
	}
	if err := fileutil.Symlink(outside, filepath.Join(root, "out-link")); err != nil {
		t.Fatalf("symlink out: %v", err)
	}

	for _, cmd := range []string{
		"git -C.zqk/keystore status",
		"git -C../outside status",
		"grep secret zqk-link/keystore/auditor.priv",
		"grep secret out-link",
		"ls ~otheruser/foo",
		"ls ~",
		"ls ~/foo",
	} {
		if err := checkSandboxCommandPaths(cmd, root, ""); err == nil {
			t.Fatalf("expected sandbox path denial for %q", cmd)
		}
	}
	if err := checkSandboxCommandPaths("ls .", root, ".zqk/keystore"); err == nil {
		t.Fatal("expected sensitive workDir denial")
	}
	if isExplicitPathLike("") {
		t.Fatal("expected false for empty arg")
	}

	// CLI bridge helpers: missing command path, unsafe binary checks, ZQK_STABLE_BINARY_PATH.
	if _, err := ExecuteCLICommandViaMCPWithContext(context.Background(), map[string]any{}, nil, nil); err == nil {
		t.Fatal("expected missing _command_path error")
	}
	if !isUnsafeCLIBridgeBinary("") || !isUnsafeCLIBridgeBinary(filepath.Join(root, "mcp.test")) || !isUnsafeCLIBridgeBinary(filepath.Join(root, "go-build123", "exe")) || isUnsafeCLIBridgeBinary(filepath.Join(root, "bin", "zqk")) {
		t.Fatal("unexpected isUnsafeCLIBridgeBinary results")
	}
	fakeBin := filepath.Join(root, "zqk-fake")
	if err := fileutil.WriteExecutableFile(fakeBin, []byte("#!/bin/sh\necho ok\n")); err != nil {
		t.Fatalf("write fakeBin: %v", err)
	}
	if abs, ok := acceptCLIBridgeBinary(fakeBin); !ok || abs == "" {
		t.Fatalf("expected fakeBin accepted, got %q ok=%v", abs, ok)
	}
	if _, ok := acceptCLIBridgeBinary(filepath.Join(root, "missing-bin")); ok {
		t.Fatal("expected missing binary rejected")
	}
	t.Setenv(zqkenv.StableBinaryPath().Name(), fakeBin)
	if got, err := findExecutableBinary(); err != nil || got == "" {
		t.Fatalf("expected ZQK_STABLE_BINARY_PATH resolved, got %q err=%v", got, err)
	}
}

func TestMessageProcessorAndServeCoordinator_BoundaryPaths(t *testing.T) {
	srv := NewServer()
	noopH := stubAsyncHandler{fn: func(context.Context, string, json.RawMessage) (any, error) { return nil, nil }}
	mp := NewMessageProcessor(srv, noopH, panicTransport{})
	var nilMP *MessageProcessor
	nilMP.SetTLSConnectionState(nil)
	readRes := <-mp.ReadMessageAsync(bufio.NewReader(strings.NewReader("{}\n")))
	if readRes.Err == nil || !strings.Contains(readRes.Err.Error(), "panic in transport.ReadMessage") {
		t.Fatalf("expected panic error from ReadMessageAsync, got %v", readRes.Err)
	}
	var out bytes.Buffer
	bw := bufio.NewWriter(&out)
	if err := mp.handleParseError(errors.New("bad"), &MessageFormat{IsRawJSON: true}, bw); err == nil {
		t.Fatal("expected direct write failure from panicTransport.WriteMessage")
	}
	q := srv.queueForWriter(bw, &MessageFormat{IsRawJSON: true})
	q.Stop()
	if err := mp.handleParseError(errors.New("bad"), &MessageFormat{IsRawJSON: true}, bw); err == nil {
		t.Fatal("expected inactive queue fallback write failure")
	}
	_ = mp.recoverHandlerPanic("request", "ping", 42, "boom")

	var nilSC *ServeCoordinator
	nilSC.SetIdleDiagnosticWriter(&out)
	if nilSC.getIdleDiagnosticWriter() != nil {
		t.Fatal("expected nil writer on nil coordinator")
	}
	c1, cancel1 := context.WithCancel(context.Background())
	c2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	// ServeCoordinator timeout reset continuation branch (c1 cancelled after returned, replaced by c2).
	lc := NewServerLifecycleBuilder(srv).WithReaderAndWriter(strings.NewReader(""), &out).Build()
	sc := NewServeCoordinator(srv, NewMessageProcessor(srv, noopH, NewDefaultTransport()), lc)
	sc.SetIdleDiagnosticWriter(&out)
	sc.SetTimeoutManager(&authDocTimeoutManager{ctxs: []context.Context{c1, c2}})
	cancel1()
	_ = sc.ServeLoop()
}
