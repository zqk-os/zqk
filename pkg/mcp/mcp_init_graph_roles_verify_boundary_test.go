package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingUpdateSessionStore struct {
	boundarySessionStore
	updateErr error
}

func (s *failingUpdateSessionStore) UpdateSession(string, *interactive.LoopState) error {
	return s.updateErr
}

func TestServerInitHelpers_AuthStrategiesAndRolesBoundaries(t *testing.T) {
	srv := NewServer()
	// Storage returning error exercises enabledAuthStrategiesOrDefault error fallback.
	srv.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *mcpQueryStorageContext, any) (any, error) {
			return nil, errors.New("auth strategy query boom")
		},
	}
	defaults := srv.enabledAuthStrategiesOrDefault(context.Background(), "cli-1")
	if !defaults[authStrategyKeystore] || !defaults[authStrategyUsernamePassword] {
		t.Fatalf("expected fallback defaults, got %v", defaults)
	}

	// Storage returning oauth + pat enabled exercises OAuth and PAT elicitation params.
	srv.storageProvider = &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *mcpQueryStorageContext, any) (any, error) {
			return map[string]any{
				"objects": []map[string]any{
					{"strategy_type": authStrategyOAuth, "enabled": true, "status": "active"},
					{"strategy_type": authStrategyPersonalAccessToken, "enabled": true, "status": "active"},
				},
			}, nil
		},
	}
	_, _, authErr := srv.handleAuthenticationFlow(context.Background(), "cli-2", map[string]any{}, InitializeParams{})
	if authErr == nil {
		t.Fatal("expected elicitation error for unauthenticated client")
	}

	// validateRolesAgainstSystem skips non-string elements in []any and handles CSV strings.
	if err := srv.validateRolesAgainstSystem(map[string]any{clientInfoRoles: []any{123}}); err != nil {
		t.Fatalf("expected nil for empty valid roles after skipping non-string, got %v", err)
	}

	// initializeSecurityContext with connection state and session_id + traceWriter exercises session update goroutine.
	var traceBuf bytes.Buffer
	srv.traceWriter = &traceBuf
	srv.SetProjectRoot(t.TempDir())
	cs := newMCPConnectionState()
	ctx := withMCPConnectionState(context.Background(), cs)
	srv.initializeSecurityContext(ctx, map[string]any{
		clientInfoAccountID: "ACC-1",
		clientInfoSessionID: "MCP-NONEXISTENT-SESSION",
	})
	cs.mu.RLock()
	gotSessionID := cs.sessionID
	cs.mu.RUnlock()
	if gotSessionID != "MCP-NONEXISTENT-SESSION" {
		t.Fatalf("expected sessionID bound on connState, got %q", gotSessionID)
	}
}

func TestGraphConnectionAndRoleGuidance_BoundaryPaths(t *testing.T) {
	t.Setenv("ZQK_BOUNDARY_TEST_ENV_STR", "hello")
	t.Setenv("ZQK_BOUNDARY_TEST_ENV_INT", "42")
	t.Setenv("ZQK_BOUNDARY_TEST_ENV_BAD", "not-an-int")
	if got := getEnvOrDefaultAny([]string{"ZQK_UNSET_XYZ", "ZQK_BOUNDARY_TEST_ENV_STR"}, "def"); got != "hello" {
		t.Fatalf("expected hello, got %q", got)
	}
	if got := getEnvIntOrDefaultAny([]string{"ZQK_BOUNDARY_TEST_ENV_BAD", "ZQK_BOUNDARY_TEST_ENV_INT"}, 7); got != 42 {
		t.Fatalf("expected 42, got %d", got)
	}
	if got := getEnvIntOrDefaultAny([]string{"ZQK_BOUNDARY_TEST_ENV_BAD"}, 7); got != 7 {
		t.Fatalf("expected default 7, got %d", got)
	}

	t.Setenv(brand.EnvVar(graphEnvSuffixEnabled), "false")
	t.Setenv(brand.DefaultEnvPrefix+"_"+graphEnvSuffixEnabled, "false")
	t.Setenv("GRAPH_ENABLED", "false")
	gm := &GraphConnectionManager{}
	if _, err := gm.GetPool(context.Background()); err == nil {
		t.Fatal("expected graph disabled error")
	}
	if _, _, err := gm.ExecuteTraversal(context.Background(), "N1", "REL", "incoming", 2, nil, nil, 10); err == nil {
		t.Fatal("expected ExecuteTraversal error when graph disabled")
	}
	if _, _, err := gm.ResolveReferences(context.Background(), []string{"BLI-1"}, false, 0, 0); err == nil {
		t.Fatal("expected ResolveReferences error when graph disabled")
	}

	// RoleAwarePromptGenerator workflow policy formatting with blank lines.
	gen := &RoleAwarePromptGenerator{
		role:  "developer",
		roles: []string{"developer", "reviewer"},
		context: &ProjectContext{
			Workflows: &WorkflowsContext{
				GitBranchPolicy: &PolicySummary{Body: "line1\n\nline2"},
				PRPolicy:        &PolicySummary{Body: "pr1\n\npr2"},
			},
		},
	}
	prompt := gen.GenerateExecutionContextPrompt()
	if !strings.Contains(prompt, "Git Branch Workflow") || !strings.Contains(prompt, "Pull Request Workflow") {
		t.Fatalf("expected workflow sections in prompt, got %q", prompt)
	}

	// storageRoleLoader and storageCriteriaLoader nil/error/not-found/skip boundaries.
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	if _, err := (&storageRoleLoader{}).LoadRole(ctx, sec, "r1"); err == nil {
		t.Fatal("expected nil storage error for role loader")
	}
	if _, err := (&storageCriteriaLoader{}).LoadCriteria(ctx, sec, "c1"); err == nil {
		t.Fatal("expected nil storage error for criteria loader")
	}
	emptyStore := &boundaryStubStorage{}
	rl := &storageRoleLoader{storage: emptyStore}
	if roles, err := rl.LoadRolesByIDs(ctx, sec, []string{"missing"}); err != nil || len(roles) != 0 {
		t.Fatalf("expected empty roles on not-found, got %v err=%v", roles, err)
	}
	errStore := &boundaryStubStorage{
		listFn: func(context.Context, *pkgctx.SecurityContext, *mcpQueryStorageContext, any) (any, error) {
			return nil, errors.New("list boom")
		},
	}
	clErr := &storageCriteriaLoader{storage: errStore}
	if crits, err := clErr.LoadCriteriaByIDs(ctx, sec, []string{"c1"}); err != nil || len(crits) != 0 {
		t.Fatalf("expected skipped error in LoadCriteriaByIDs, got %v err=%v", crits, err)
	}
	clEmpty := &storageCriteriaLoader{storage: emptyStore}
	if _, err := clEmpty.LoadCriteria(ctx, sec, "missing"); err == nil {
		t.Fatal("expected criteria not found error")
	}
}

func TestToolsVerificationAndInteractiveHandlers_BoundaryPaths(t *testing.T) {
	// handleAgentTriggerVerificationTool with pgm=nil and empty PATH triggers cmd.Start() error immediately.
	t.Setenv("PATH", "")
	srv := NewServer()
	srv.processGroupManager = nil
	res, err := srv.handleAgentTriggerVerificationTool(context.Background(), map[string]any{objects.FieldKeyTarget: "all"})
	if err != nil || res == nil {
		t.Fatalf("expected async trigger response, got %v err=%v", res, err)
	}

	// advanceInteractiveLoop with nil builder -> CreateSession; and UpdateSession error path.
	fieldReg := objects.GetGlobalFieldRegistry()
	tmplGen := interactive.NewTemplateGenerator(fieldReg)
	loop := interactive.NewTemplateLoop(tmplGen)
	store := &failingUpdateSessionStore{updateErr: errors.New("update session boom")}
	sid, state, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", objects.KindBacklogItem, "1.0", nil, nil, map[string]any{"title": "T1"})
	if err != nil || sid == "" || state == nil {
		t.Fatalf("expected CreateSession path success, got sid=%q state=%v err=%v", sid, state, err)
	}
	if _, _, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", objects.KindBacklogItem, "1.0", state, nil, map[string]any{"title": "T2"}); err == nil {
		t.Fatal("expected UpdateSession error")
	}

	// TMPDIR pointing to nonexistent path exercises CreateTemp failure in builder and template paths.
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "no-such-tmp-dir"))
	srvNoStorage := NewServer()
	if _, err := createInteractiveObjectViaBuilder(context.Background(), srvNoStorage, store, "s1", objects.KindBacklogItem, &boundaryStubInstanceBuilder{}); err == nil {
		t.Fatal("expected CreateTemp error in createInteractiveObjectViaBuilder")
	}
	if _, err := createInteractiveObjectViaTemplate(context.Background(), srvNoStorage, store, "s1", objects.KindBacklogItem, &interactive.LoopState{FilledTemplate: "id: X\n"}); err == nil {
		t.Fatal("expected CreateTemp error in createInteractiveObjectViaTemplate")
	}
}

func TestPermissionCacheCLIBridgeAndServerContext_BoundaryPaths(t *testing.T) {
	// PermissionCache ActivateUser & DeactivateUser with eventEmitter emit events.
	pc := NewPermissionCache(nil)
	pc.eventEmitter = NewEventEmitter(8)
	if err := pc.ActivateUser("ACC-ACT"); err != nil {
		t.Fatalf("ActivateUser: %v", err)
	}
	if err := pc.DeactivateUser("ACC-ACT"); err != nil {
		t.Fatalf("DeactivateUser: %v", err)
	}

	// parseCommandOutputForArgs non-JSON format with JSON body returns parsed map.
	parsed := parseCommandOutputForArgs([]string{"--format", "yaml"}, `{"ok":true}`, bytes.Buffer{}, nil)
	if parsed["ok"] != true {
		t.Fatalf("expected parsed JSON map, got %v", parsed)
	}

	// buildCommandEnvironment fails delegation signing when HOME is a regular file.
	badRoot := t.TempDir()
	badHome := filepath.Join(badRoot, "home-file")
	if err := fileutil.WriteStandardFile(badHome, []byte("file")); err != nil {
		t.Fatalf("write home blocker: %v", err)
	}
	t.Setenv("HOME", badHome)
	if _, err := buildCommandEnvironment(&pkgctx.SecurityContext{AccountID: "ACC-SIGN"}, badRoot, 0, nil); err == nil {
		t.Fatal("expected delegation token signing error")
	}

	// executeCommand blocks kernel bypass via handslapper strict mode.
	if _, _, err := executeCommand(context.Background(), "rm", []string{"-rf", ".zqk/process"}, nil, t.TempDir(), nil, "bypass"); err == nil {
		t.Fatal("expected handslapper drift error")
	}

	// Server.effectiveSecurityContext with delegated context & effectiveAllowedFormats in multiClient mode.
	srv := NewServer()
	delSec := &pkgctx.SecurityContext{AccountID: "ACC-DEL"}
	delCtx := pkgctx.WithDelegatedSecurityContext(context.Background(), delSec)
	if got := srv.effectiveSecurityContext(delCtx); got != delSec {
		t.Fatalf("expected delegated security context, got %v", got)
	}
	srv.multiClient.Store(true)
	if fmts := srv.effectiveAllowedFormats(context.Background()); fmts != nil {
		t.Fatalf("expected nil allowed formats without config, got %v", fmts)
	}
	cfg := &ServerConfig{}
	cfg.MCPServer.Security.AllowedFormats = []string{"json", "yaml"}
	srv.SetConfig(cfg)
	if fmts := srv.effectiveAllowedFormats(context.Background()); len(fmts) != 2 {
		t.Fatalf("expected 2 allowed formats from config, got %v", fmts)
	}
}

func TestMTLSListHandlersCoreSurfaceAndReports_BoundaryPaths(t *testing.T) {
	if isMTLSAccountIDToken("") || isMTLSAccountIDToken("bad/id") || !isMTLSAccountIDToken("account:alice") || !isMTLSAccountIDToken("ACC-123") {
		t.Fatal("unexpected isMTLSAccountIDToken results")
	}
	if email, err := extractUniqueEmailSAN([]string{"   ", "alice@example.com"}); err != nil || email != "alice@example.com" {
		t.Fatalf("expected alice@example.com, got %q err=%v", email, err)
	}

	root := t.TempDir()
	writeBoundaryCASAccountFixture(t, root, map[string]string{
		"legacy-noid": "kind: account\nstatus: active\n",
		"ACC-OK":      "id: ACC-OK\nkind: account\nstatus: active\nroles:\n  - dev\npermissions:\n  - read:*\n",
	})
	srv := NewServer()
	srv.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: root}
	if _, _, _, err := srv.resolveVerifiedMTLSAccount("legacy-noid", root); err == nil {
		t.Fatal("expected missing canonical account id error")
	}
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: "ACC-OK"}}
	cs := newMCPConnectionState()
	cs.setTLSConnectionState(&tls.ConnectionState{HandshakeComplete: true, VerifiedChains: [][]*x509.Certificate{{leaf}}})
	if ci, acc, handled, err := srv.authenticateFromVerifiedMTLS(withMCPConnectionState(context.Background(), cs), nil, InitializeParams{}); err != nil || !handled || acc != "ACC-OK" || ci == nil {
		t.Fatalf("expected mTLS auth with nil clientInfo, got acc=%q handled=%v err=%v", acc, handled, err)
	}

	// handleResourcesGet load failure + buildRoleAwarePromptGenerator empty root + buildRolePromptRenderer default viewer role.
	srv.RegisterResource("file://missing-resource-xyz.md", "Missing", "desc", "text/markdown")
	if _, err := srv.handleResourcesGet(context.Background(), "resources/get", json.RawMessage(`{"uri":"file://missing-resource-xyz.md"}`)); err == nil {
		t.Fatal("expected resource load error")
	}
	srvEmptyRoot := NewServer()
	srvEmptyRoot.initCtx = &pkgctx.CliInitializationContext{ProjectRoot: ""}
	if srvEmptyRoot.buildRoleAwarePromptGenerator(context.Background(), []string{"dev"}, nil) != nil {
		t.Fatal("expected nil generator for empty project root")
	}
	gen := &RoleAwarePromptGenerator{guidanceGenerator: NewRoleGuidanceGenerator(nil)}
	roCtx := pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{AccountID: "ACC-NOROLE"})
	if srvEmptyRoot.buildRolePromptRenderer(roCtx, gen) == nil {
		t.Fatal("expected renderer with fallback viewer role and generator guidance")
	}
}

func TestCoreSurfaceAndReportMetrics_BoundaryPaths(t *testing.T) {
	// isContainedWithinRealRoot with nonexistent root and ENOTDIR target.
	if isContainedWithinRealRoot(filepath.Join(t.TempDir(), "no-such-root"), "/x") {
		t.Fatal("expected false for nonexistent root")
	}
	root := t.TempDir()
	blocker := filepath.Join(root, "file-blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if isContainedWithinRealRoot(root, filepath.Join(blocker, "child.txt")) {
		t.Fatal("expected false on ENOTDIR target")
	}

	// collectWorkspaceMaturationCounts with empty root, broken symlink, and invalid YAML.
	if c := collectWorkspaceMaturationCounts(""); c.matured != 0 || c.draft != 0 || c.pending != 0 {
		t.Fatalf("expected zero counts for empty root, got %+v", c)
	}
	procDir := filepath.Join(root, paths.ProcessDir)
	if err := fileutil.EnsureDir(procDir); err != nil {
		t.Fatalf("mkdir process: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(procDir, "missing"), filepath.Join(procDir, "broken.yaml")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(procDir, "bad.yaml"), []byte("status: [bad")); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	_ = collectWorkspaceMaturationCounts(root)

	// enrichVitalityReportArgs early return when all keys already present.
	preset := map[string]any{
		reportKeyHealthScore:    99,
		reportKeyMemoryUsageMB:  1.0,
		reportKeyGoroutineCount: 5,
		reportKeyCircuitHealth:  "healthy",
	}
	if got := enrichVitalityReportArgs(root, preset); got[reportKeyHealthScore] != 99 {
		t.Fatalf("expected preset vitality args preserved, got %v", got)
	}

	// scanQAEvidenceDirs with broken symlink, bad yaml, failed and skipped statuses.
	qaDir := filepath.Join(root, "qa-ev")
	if err := fileutil.EnsureDir(qaDir); err != nil {
		t.Fatalf("mkdir qa-ev: %v", err)
	}
	if err := fileutil.Symlink(filepath.Join(qaDir, "missing"), filepath.Join(qaDir, "broken.yaml")); err != nil {
		t.Fatalf("symlink qa: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(qaDir, "bad.yaml"), []byte("status: [bad")); err != nil {
		t.Fatalf("write bad qa yaml: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(qaDir, "fail.yaml"), []byte("status: failed\n")); err != nil {
		t.Fatalf("write fail qa yaml: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(qaDir, "skip.yaml"), []byte("status: skipped\n")); err != nil {
		t.Fatalf("write skip qa yaml: %v", err)
	}
	qaCounts, found := scanQAEvidenceDirs([]string{qaDir})
	if !found || qaCounts.failed != 1 || qaCounts.skipped != 1 {
		t.Fatalf("expected failed=1 skipped=1, got %+v found=%v", qaCounts, found)
	}
}
