package mcp

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubMissingSpecLoader struct{}

func (stubMissingSpecLoader) LoadSpecWithInheritance(string) (Spec, error) {
	return nil, errors.New("spec not found")
}

// TestServer_StaticFloor_NoTypeErasedDependencyFields enforces CRIT-1797914380079525000-ab07bb1e:
// pkg/mcp.Server must declare secCtx, rootCommand, permissionCache, and specAccessControl
// as concrete typed contracts (never any or empty interface{}), and no field on Server
// nor its typed dependency accessors may regress to type-erased any / interface{}.
func TestServer_StaticFloor_NoTypeErasedDependencyFields(t *testing.T) {
	t.Parallel()

	fset, file := parseServerGoAST(t)
	serverStruct := findServerStructType(t, file)

	expectedFields := map[string]string{
		"secCtx":            "*pkgctx.SecurityContext",
		"rootCommand":       "*cobra.Command",
		"permissionCache":   "*PermissionCache",
		"specAccessControl": "*SpecAccessControl",
	}
	seen := make(map[string]string, len(expectedFields))

	for _, field := range serverStruct.Fields.List {
		typeStr := formatASTExpr(t, fset, field.Type)
		isErased := isTypeErasedASTExpr(field.Type)
		if len(field.Names) == 0 {
			if isErased {
				t.Errorf("embedded Server field has type-erased declaration %q", typeStr)
			}
			continue
		}
		for _, nameIdent := range field.Names {
			fieldName := nameIdent.Name
			if isErased {
				t.Errorf("Server.%s must not be type-erased (got %q)", fieldName, typeStr)
			}
			if _, tracked := expectedFields[fieldName]; tracked {
				seen[fieldName] = typeStr
			}
		}
	}

	for fieldName, wantType := range expectedFields {
		gotType, ok := seen[fieldName]
		if !ok {
			t.Errorf("expected field Server.%s (%s) not found in server.go", fieldName, wantType)
			continue
		}
		if gotType != wantType {
			t.Errorf("Server.%s type = %q, want %q", fieldName, gotType, wantType)
		}
	}

	assertTypedServerAccessorsAST(t, fset, file)
}

func parseServerGoAST(t *testing.T) (*token.FileSet, *ast.File) {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	serverPath := filepath.Join(filepath.Dir(thisFile), "server.go")
	src, err := fileutil.ReadFile(serverPath)
	if err != nil {
		t.Fatalf("read %s: %v", serverPath, err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, serverPath, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", serverPath, err)
	}
	return fset, file
}

func findServerStructType(t *testing.T, file *ast.File) *ast.StructType {
	t.Helper()

	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.TYPE {
			continue
		}
		for _, spec := range genDecl.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok || typeSpec.Name.Name != "Server" {
				continue
			}
			structType, ok := typeSpec.Type.(*ast.StructType)
			if !ok {
				t.Fatalf("type Server is %T, want *ast.StructType", typeSpec.Type)
			}
			return structType
		}
	}
	t.Fatal("type Server struct not found in server.go")
	return nil
}

func isTypeErasedASTExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name == "any"
	case *ast.InterfaceType:
		return e.Methods == nil || len(e.Methods.List) == 0
	case *ast.StarExpr:
		return isTypeErasedASTExpr(e.X)
	default:
		return false
	}
}

func formatASTExpr(t *testing.T, fset *token.FileSet, expr ast.Expr) string {
	t.Helper()

	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, expr); err != nil {
		t.Fatalf("format AST expr: %v", err)
	}
	return buf.String()
}

func assertTypedServerAccessorsAST(t *testing.T, fset *token.FileSet, file *ast.File) {
	t.Helper()

	checkedMethods := map[string]bool{
		"GetRootCommand":       false,
		"SetRootCommand":       false,
		"GetSecurityContext":   false,
		"SetSecurityContext":   false,
		"GetPermissionCache":   false,
		"SetPermissionCache":   false,
		"GetSpecAccessControl": false,
		"SetSpecAccessControl": false,
	}

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name == nil {
			continue
		}
		if _, tracked := checkedMethods[fn.Name.Name]; !tracked {
			continue
		}
		checkedMethods[fn.Name.Name] = true
		if fn.Type.Params != nil {
			for _, p := range fn.Type.Params.List {
				if isTypeErasedASTExpr(p.Type) {
					t.Errorf("Server.%s parameter has type-erased type %q", fn.Name.Name, formatASTExpr(t, fset, p.Type))
				}
			}
		}
		if fn.Type.Results != nil {
			for _, r := range fn.Type.Results.List {
				if isTypeErasedASTExpr(r.Type) {
					t.Errorf("Server.%s return value has type-erased type %q", fn.Name.Name, formatASTExpr(t, fset, r.Type))
				}
			}
		}
	}

	for methodName, found := range checkedMethods {
		if !found {
			t.Errorf("expected typed accessor Server.%s not found in server.go", methodName)
		}
	}
}

func TestServer_TypedContracts_GettersSettersAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilServer *Server
	ctx := context.Background()
	if nilServer.GetRootCommand() != nil {
		t.Fatal("expected nil root command on nil Server")
	}
	if nilServer.GetSecurityContext() != nil {
		t.Fatal("expected nil security context on nil Server")
	}
	if nilServer.GetPermissionCache() != nil {
		t.Fatal("expected nil permission cache on nil Server")
	}
	if nilServer.GetSpecAccessControl() != nil {
		t.Fatal("expected nil spec access control on nil Server")
	}
	if nilServer.effectiveSecurityContext(ctx) != nil {
		t.Fatal("expected nil effectiveSecurityContext on nil Server")
	}
	if nilServer.effectiveAllowedFormats(ctx) != nil {
		t.Fatal("expected nil effectiveAllowedFormats on nil Server")
	}
	if got := nilServer.effectiveClientID(ctx); got != "" {
		t.Fatalf("nilServer.effectiveClientID() = %q, want empty", got)
	}
	if got := nilServer.resolveCanonicalFlagKey("object list", "fields"); got != "fields" {
		t.Fatalf("nilServer.resolveCanonicalFlagKey() = %q, want %q", got, "fields")
	}
	if got := nilServer.GetProjectRoot(); got != "." {
		t.Fatalf("nilServer.GetProjectRoot() = %q, want %q", got, ".")
	}

	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")

	rootCmd := &cobra.Command{Use: "zqk"}
	secCtx := pkgctx.NewSecurityContext("ACC-TYPED", []string{"developer"}, []string{"read:*"})
	pc := NewPermissionCache(nil)
	sac := NewSpecAccessControl(nil)

	s.SetRootCommand(rootCmd)
	s.SetSecurityContext(secCtx)
	s.SetPermissionCache(pc)
	s.SetSpecAccessControl(sac)

	if got := s.GetRootCommand(); got != rootCmd {
		t.Fatalf("GetRootCommand() = %v, want %v", got, rootCmd)
	}
	if got := s.GetSecurityContext(); got != secCtx {
		t.Fatalf("GetSecurityContext() = %v, want %v", got, secCtx)
	}
	if got := s.GetPermissionCache(); got != pc {
		t.Fatalf("GetPermissionCache() = %v, want %v", got, pc)
	}
	if got := s.GetSpecAccessControl(); got != sac {
		t.Fatalf("GetSpecAccessControl() = %v, want %v", got, sac)
	}
	if got := s.GetCallerAccountID(); got != "ACC-TYPED" {
		t.Fatalf("GetCallerAccountID() = %q, want %q", got, "ACC-TYPED")
	}
	if got := s.getRateLimitKey(true); got != "ACC-TYPED" {
		t.Fatalf("getRateLimitKey(true) = %q, want %q", got, "ACC-TYPED")
	}
	if got := s.getRateLimitKey(false); got != "global" {
		t.Fatalf("getRateLimitKey(false) = %q, want %q", got, "global")
	}

	// Clearing all typed providers back to nil must leave accessors deterministic.
	s.SetRootCommand(nil)
	s.SetSecurityContext(nil)
	s.SetPermissionCache(nil)
	s.SetSpecAccessControl(nil)

	if s.GetRootCommand() != nil || s.GetSecurityContext() != nil || s.GetPermissionCache() != nil || s.GetSpecAccessControl() != nil {
		t.Fatal("expected all typed providers to clear to nil")
	}
	if got := s.GetCallerAccountID(); got != "" {
		t.Fatalf("GetCallerAccountID() after nil reset = %q, want empty", got)
	}
	if got := s.getRateLimitKey(true); got != "global" {
		t.Fatalf("getRateLimitKey(true) after nil reset = %q, want %q", got, "global")
	}
}

func TestServer_TypedContracts_NilProvidersFailClosed(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")
	s.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: projectRoot})

	ctx := context.Background()
	secCtx := pkgctx.NewSecurityContext("ACC-NIL-TEST", []string{"developer"}, []string{"read:*"})

	// Nil rootCommand fails closed across ontology, bootstrap, and flag lookup.
	if _, err := s.handleCLIOntology(); err == nil {
		t.Fatal("expected error from handleCLIOntology when rootCommand is nil")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != ServerError {
			t.Fatalf("handleCLIOntology error = %v, want JSONRPCError(ServerError)", err)
		}
	}
	if s.shouldBootstrapCLITools() {
		t.Fatal("expected shouldBootstrapCLITools() == false when rootCommand is nil")
	}
	if err := bootstrapCLIToolsForServerWithConfig(s, nil, secCtx, projectRoot, nil); err == nil {
		t.Fatal("expected error from bootstrapCLIToolsForServerWithConfig when rootCmd is nil")
	}
	s.SetSecurityContext(secCtx)
	if err := s.BootstrapCLITools(); err == nil {
		t.Fatal("expected error from BootstrapCLITools when rootCommand is nil")
	}
	if got := s.resolveCanonicalFlagKey("object list", "fields"); got != "fields" {
		t.Fatalf("resolveCanonicalFlagKey with nil rootCommand = %q, want %q", got, "fields")
	}

	// Nil secCtx fails closed across bootstrap, CLI execution, format checks, and multi-client isolation.
	s.SetSecurityContext(nil)
	s.SetRootCommand(&cobra.Command{Use: "zqk"})
	if err := s.BootstrapCLITools(); err == nil {
		t.Fatal("expected error from BootstrapCLITools when secCtx is nil")
	}
	if err := bootstrapCLIToolsForServerWithConfig(s, &cobra.Command{Use: "zqk"}, nil, projectRoot, nil); err == nil {
		t.Fatal("expected error from bootstrapCLIToolsForServerWithConfig when secCtx is nil")
	}
	if _, err := executeCLICommandWithContextForServer(ctx, map[string]any{"_command_path": "status"}, nil, projectRoot, nil, s); err == nil {
		t.Fatal("expected error from executeCLICommandWithContextForServer when secCtx is nil")
	}
	if _, err := s.executeCLICommandWithContext(ctx, map[string]any{"_command_path": "status"}); err == nil {
		t.Fatal("expected error from executeCLICommandWithContext when secCtx is nil")
	}
	if allowed, reason := s.CheckFormatPermission(ctx, "json"); allowed || reason != "no security context" {
		t.Fatalf("CheckFormatPermission without secCtx = (%v, %q), want (false, %q)", allowed, reason, "no security context")
	}

	// Multi-client mode must fail closed when request ctx lacks per-connection SecurityContext.
	s.multiClient.Store(true)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-ADMIN", []string{"admin"}, []string{"*"}))
	if got := s.effectiveSecurityContext(ctx); got != nil {
		t.Fatalf("multiClient effectiveSecurityContext without conn state = %v, want nil", got)
	}
	if allowed, reason := s.CheckFormatPermission(ctx, "json"); allowed || reason != "no security context" {
		t.Fatalf("multiClient CheckFormatPermission without conn secCtx = (%v, %q), want (false, %q)", allowed, reason, "no security context")
	}

	// Nil permissionCache and nil secCtx on PermissionCache / SpecAccessControl fail closed without panic.
	var nilPC *PermissionCache
	if h, m, inv := nilPC.GetPermissionCacheStats(); h != 0 || m != 0 || inv != 0 {
		t.Fatalf("nil PermissionCache stats = (%d,%d,%d), want (0,0,0)", h, m, inv)
	}
	if err := NewPermissionCache(nil).BuildPermissionCache(nil); err == nil {
		t.Fatal("expected BuildPermissionCache(nil) to fail closed")
	}
	sac := NewSpecAccessControl(nil)
	sampleObj := map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal", "title": "secret"}
	if sac.HasObjectAccess(sampleObj, nil) {
		t.Fatal("expected SpecAccessControl.HasObjectAccess with nil secCtx to fail closed")
	}
	if sac.HasFieldAccess("title", sampleObj, nil, "read") {
		t.Fatal("expected SpecAccessControl.HasFieldAccess with nil secCtx to fail closed")
	}
	if sac.HasCascadingAccess(sampleObj, sampleObj, nil) {
		t.Fatal("expected SpecAccessControl.HasCascadingAccess with nil secCtx to fail closed")
	}
	filtered := sac.FilterObjectFields(sampleObj, nil, "read")
	if filtered["error_code"] != Unauthenticated || filtered["error_type"] != "unauthenticated" {
		t.Fatalf("FilterObjectFields with nil secCtx = %#v, want Unauthenticated error map", filtered)
	}
}

func TestServer_TypedContracts_DeniedPermissionsAndInactiveUsersFailClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")

	// Denied client-level allowedFormats fails closed even for admin role.
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-ADMIN", []string{"admin"}, []string{"*"}))
	s.SetAllowedFormats([]string{"json"})
	if allowed, reason := s.CheckFormatPermission(ctx, "yaml"); allowed || !strings.Contains(reason, "not allowed for this client") {
		t.Fatalf("CheckFormatPermission(yaml) with allowedFormats=[json] = (%v, %q), want denied", allowed, reason)
	}
	if allowed, _ := s.CheckFormatPermission(ctx, "json"); !allowed {
		t.Fatal("expected json format to be allowed when in allowedFormats")
	}

	// Connection-scoped allowedFormats restriction takes precedence and fails closed.
	cs := newMCPConnectionState()
	cs.setSecurityContext(pkgctx.NewSecurityContext("ACC-CONN", []string{"developer"}, []string{"read:*"}))
	cs.setAllowedFormats([]string{"table"})
	connCtx := withMCPConnectionState(ctx, cs)
	if allowed, reason := s.CheckFormatPermission(connCtx, "json"); allowed || !strings.Contains(reason, "not allowed for this client") {
		t.Fatalf("connection-scoped CheckFormatPermission(json) = (%v, %q), want denied", allowed, reason)
	}

	// Non-admin without stream:* or read:* cannot use streaming formats.
	s.SetAllowedFormats(nil)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-NO-STREAM", []string{"viewer"}, []string{"write:goal"}))
	for _, streamFmt := range []string{"json-rpc", "stream"} {
		if allowed, reason := s.CheckFormatPermission(ctx, streamFmt); allowed || !strings.Contains(reason, "streaming format requires") {
			t.Fatalf("CheckFormatPermission(%q) without stream/read perm = (%v, %q), want denied", streamFmt, allowed, reason)
		}
	}

	// Deactivated user fails closed across CheckFormatPermission, applyObjectAccessControl, and SpecAccessControl.
	pc := NewPermissionCache(nil)
	if err := pc.DeactivateUser("ACC-INACTIVE"); err != nil {
		t.Fatalf("DeactivateUser failed: %v", err)
	}
	inactiveAdmin := pkgctx.NewSecurityContext("ACC-INACTIVE", []string{"admin"}, []string{"*"})
	s.SetPermissionCache(pc)
	s.SetSecurityContext(inactiveAdmin)

	if allowed, reason := s.CheckFormatPermission(ctx, "json"); allowed || reason != "user is inactive" {
		t.Fatalf("CheckFormatPermission inactive user = (%v, %q), want (false, %q)", allowed, reason, "user is inactive")
	}

	acResult := applyObjectAccessControl(map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal"}, inactiveAdmin, pc)
	if acResult["error_code"] != AccountInactive || acResult["error_type"] != "account_inactive" {
		t.Fatalf("applyObjectAccessControl inactive user = %#v, want AccountInactive", acResult)
	}

	sac := NewSpecAccessControl(nil)
	sac.SetPermissionCache(pc)
	s.SetSpecAccessControl(sac)
	if sac.HasFieldAccess("title", map[string]any{objects.FieldKeyID: "OBJ-1", objects.FieldKeyKind: "goal"}, inactiveAdmin, "read") {
		t.Fatal("expected SpecAccessControl.HasFieldAccess to deny inactive user even with admin role")
	}
}

func TestServer_TypedContracts_UnauthorizedToolAndCLIInvocationsFailClosed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")
	s.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: t.TempDir()})

	var runnerCalls atomic.Int32
	s.SetInProcessCLIRunner(func(_ context.Context, _ string, _ []string) (any, error) {
		runnerCalls.Add(1)
		return map[string]any{"success": true}, nil
	})

	// 1. CLI tool invocation without SecurityContext fails closed before reaching runner.
	if _, err := s.HandleToolCall(ctx, "cli_system_status", map[string]any{}); err == nil {
		t.Fatal("expected CLI tool call without secCtx to fail closed")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != InvalidFormat {
			t.Fatalf("CLI call without secCtx error = %v, want JSONRPCError(InvalidFormat)", err)
		}
	}

	// 2. CLI tool invocation with disallowed format fails closed before reaching runner.
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-DEV", []string{"developer"}, []string{"read:*"}))
	s.SetAllowedFormats([]string{"json"})
	if _, err := s.HandleToolCall(ctx, "cli_system_status", map[string]any{objects.FieldKeyFormat: "yaml"}); err == nil {
		t.Fatal("expected CLI tool call with disallowed format to fail closed")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != InvalidFormat {
			t.Fatalf("CLI call with disallowed format error = %v, want JSONRPCError(InvalidFormat)", err)
		}
	}

	// 3. CLI tool invocation for deactivated user fails closed before reaching runner.
	pc := NewPermissionCache(nil)
	if err := pc.DeactivateUser("ACC-DEV"); err != nil {
		t.Fatalf("DeactivateUser failed: %v", err)
	}
	s.SetPermissionCache(pc)
	if _, err := s.HandleToolCall(ctx, "cli_system_status", map[string]any{objects.FieldKeyFormat: "json"}); err == nil {
		t.Fatal("expected CLI tool call for inactive user to fail closed")
	}
	if err := pc.ActivateUser("ACC-DEV"); err != nil {
		t.Fatalf("ActivateUser failed: %v", err)
	}

	// 4. Blocked command and unauthorized write command fail closed with PermissionDenied.
	cfg := &ServerConfig{}
	cfg.MCPServer.BlockedCommands = []string{"system secret"}
	cfg.MCPServer.WriteOperations = []string{"object create"}
	cfg.MCPServer.Security.RequireWritePermission = true
	s.SetConfig(cfg)

	if _, err := s.HandleToolCall(ctx, "cli_system_secret", map[string]any{}); err == nil {
		t.Fatal("expected blocked CLI command to fail closed")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != PermissionDenied {
			t.Fatalf("blocked command error = %v, want JSONRPCError(PermissionDenied)", err)
		}
	}
	if _, err := s.HandleToolCall(ctx, "cli_object_create", map[string]any{}); err == nil {
		t.Fatal("expected unauthorized write CLI command to fail closed")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != PermissionDenied {
			t.Fatalf("unauthorized write command error = %v, want JSONRPCError(PermissionDenied)", err)
		}
	}

	// 5. Unlisted tool when allowlist is active fails closed with MethodNotFound.
	s.SetInitialized(true)
	s.toolsAllowlistApplied.Store(true)
	if _, err := s.HandleToolCall(ctx, "cli_system_status", map[string]any{}); err == nil {
		t.Fatal("expected unallowlisted tool call to fail closed")
	} else {
		var rpcErr *JSONRPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != MethodNotFound {
			t.Fatalf("unallowlisted tool error = %v, want JSONRPCError(MethodNotFound)", err)
		}
	}

	if got := runnerCalls.Load(); got != 0 {
		t.Fatalf("unauthorized CLI invocations reached runner %d times, want 0", got)
	}
}

func TestServer_TypedContracts_LifecycleAndCLIBridgeOperational(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	projectRoot := t.TempDir()
	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")

	rootCmd := &cobra.Command{Use: "zqk"}
	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Return system status",
		Run:   func(_ *cobra.Command, _ []string) {},
	}
	statusCmd.Flags().String("field", "", "single field")
	rootCmd.AddCommand(statusCmd)

	secCtx := pkgctx.NewSecurityContext("ACC-OPS", []string{"developer"}, []string{"read:*"})
	pc := NewPermissionCache(stubMissingSpecLoader{})
	if err := pc.BuildPermissionCache(secCtx); err != nil {
		t.Fatalf("BuildPermissionCache failed: %v", err)
	}
	sac := NewSpecAccessControl(stubMissingSpecLoader{})
	sac.SetPermissionCache(pc)

	s.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: projectRoot})
	s.SetRootCommand(rootCmd)
	s.SetSecurityContext(secCtx)
	s.SetPermissionCache(pc)
	s.SetSpecAccessControl(sac)
	s.SetAllowedFormats([]string{"json"})

	var capturedPath string
	s.SetInProcessCLIRunner(func(_ context.Context, commandPath string, _ []string) (any, error) {
		capturedPath = commandPath
		return map[string]any{
			objects.FieldKeyID:   "SYS-1",
			objects.FieldKeyKind: "system",
			"status":             "ok",
		}, nil
	})

	if err := s.BootstrapCLITools(); err != nil {
		t.Fatalf("BootstrapCLITools failed: %v", err)
	}
	res, err := s.HandleToolCall(ctx, "cli_status", map[string]any{objects.FieldKeyFormat: "json"})
	if err != nil {
		t.Fatalf("HandleToolCall(cli_status) failed: %v", err)
	}
	if !strings.Contains(capturedPath, "status") {
		t.Fatalf("captured commandPath = %q, want substring %q", capturedPath, "status")
	}
	resMap, ok := res.(map[string]any)
	if !ok || resMap["status"] != "ok" {
		t.Fatalf("HandleToolCall result = %#v, want status=ok", res)
	}

	// Deactivating the user must immediately enforce AccountInactive on CLI bridge result filtering.
	if err := pc.DeactivateUser("ACC-OPS"); err != nil {
		t.Fatalf("DeactivateUser failed: %v", err)
	}
	deniedRes, err := executeCLICommandWithContextForServer(ctx, map[string]any{"_command_path": "status"}, secCtx, projectRoot, pc, s)
	if err != nil {
		t.Fatalf("executeCLICommandWithContextForServer unexpected err: %v", err)
	}
	deniedMap, ok := deniedRes.(map[string]any)
	if !ok || deniedMap["error_code"] != AccountInactive {
		t.Fatalf("deactivated CLI bridge result = %#v, want AccountInactive", deniedRes)
	}

	s.RequestProcessShutdown("test_complete")
	if !s.IsShutdownRequested() {
		t.Fatal("expected IsShutdownRequested() == true after RequestProcessShutdown")
	}
}

func TestServer_TypedContracts_ConcurrentRaceFree(t *testing.T) {
	t.Parallel()

	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")
	s.SetCliInitializationContext(&pkgctx.CliInitializationContext{ProjectRoot: t.TempDir()})
	s.SetInProcessCLIRunner(func(_ context.Context, commandPath string, _ []string) (any, error) {
		return map[string]any{
			objects.FieldKeyID:   "CONC-1",
			objects.FieldKeyKind: "goal",
			"command":            commandPath,
		}, nil
	})

	ctx := context.Background()
	sharedPC := NewPermissionCache(stubMissingSpecLoader{})
	sharedSAC := NewSpecAccessControl(stubMissingSpecLoader{})
	sharedSAC.SetPermissionCache(sharedPC)
	s.SetPermissionCache(sharedPC)
	s.SetSpecAccessControl(sharedSAC)
	s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-CONC", []string{"developer"}, []string{"read:*"}))

	start := make(chan struct{})
	var wg sync.WaitGroup

	const workers = 16
	for i := 0; i < workers; i++ {
		workerID := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_farch008_typed_race", "typed Server fields concurrency").StartSimple(func() {
			defer wg.Done()
			<-start
			runTypedContractsRaceWorker(t, ctx, s, sharedPC, sharedSAC, workerID)
		})
	}

	close(start)
	wg.Wait()
}

func runTypedContractsRaceWorker(t *testing.T, ctx context.Context, s *Server, sharedPC *PermissionCache, sharedSAC *SpecAccessControl, workerID int) {
	t.Helper()

	const iterations = 30
	sampleObj := map[string]any{objects.FieldKeyID: "OBJ-RACE", objects.FieldKeyKind: "goal", "title": "race"}

	for n := 0; n < iterations; n++ {
		switch workerID % 4 {
		case 0:
			rootCmd := &cobra.Command{Use: "zqk"}
			rootCmd.Flags().String("field", "", "single field")
			s.SetRootCommand(rootCmd)
			s.SetSecurityContext(pkgctx.NewSecurityContext("ACC-CONC", []string{"developer"}, []string{"read:*"}))
			s.SetPermissionCache(sharedPC)
			s.SetSpecAccessControl(sharedSAC)
			s.SetAllowedFormats([]string{"json", "table"})
		case 1:
			if rootCmd := s.GetRootCommand(); rootCmd != nil && rootCmd.Use != "zqk" {
				t.Errorf("unexpected rootCmd.Use = %q", rootCmd.Use)
			}
			if sc := s.GetSecurityContext(); sc != nil && sc.AccountID != "ACC-CONC" {
				t.Errorf("unexpected AccountID = %q", sc.AccountID)
			}
			if formats := s.GetAllowedFormats(); len(formats) > 0 && formats[0] != "json" {
				t.Errorf("unexpected allowedFormats = %v", formats)
			}
		case 2:
			sc := pkgctx.NewSecurityContext("ACC-CONC", []string{"developer"}, []string{"read:*"})
			if err := sharedPC.BuildPermissionCache(sc); err != nil {
				t.Errorf("BuildPermissionCache failed: %v", err)
			}
			if !sharedPC.IsUserActive("ACC-CONC") {
				t.Errorf("expected ACC-CONC active")
			}
			if sharedSAC.HasObjectAccess(sampleObj, nil) {
				t.Errorf("expected HasObjectAccess with nil secCtx to fail closed")
			}
			if !sharedSAC.HasFieldAccess("title", sampleObj, sc, "read") {
				t.Errorf("expected HasFieldAccess for active developer to allow")
			}
		default:
			if allowed, reason := s.CheckFormatPermission(ctx, "json"); !allowed {
				t.Errorf("expected json allowed, got denied (%q)", reason)
			}
			if acct := s.GetCallerAccountID(); acct != "" && acct != "ACC-CONC" {
				t.Errorf("unexpected caller account ID %q", acct)
			}
			if key := s.getRateLimitKey(true); key != "global" && key != "ACC-CONC" {
				t.Errorf("unexpected rate limit key %q", key)
			}
			if s.shouldBootstrapCLITools() && s.GetRootCommand() == nil {
				t.Errorf("shouldBootstrapCLITools true with nil root command")
			}
			flags := ExtractFlags(map[string]any{"_command_path": "zqk", "fields": "a=b"}, s)
			if len(flags) == 0 {
				t.Errorf("expected non-empty extracted flags")
			}
			res, err := s.HandleToolCall(ctx, "cli_status", map[string]any{objects.FieldKeyFormat: "json"})
			if err != nil {
				t.Errorf("HandleToolCall(cli_status) failed: %v", err)
			} else if resMap, ok := res.(map[string]any); !ok || resMap[objects.FieldKeyID] != "CONC-1" {
				t.Errorf("unexpected HandleToolCall result = %#v", res)
			}
		}
	}
}

func TestServer_AccessControlAccessors_ConcurrentRaceAndNilSafety(t *testing.T) {
	t.Parallel()

	var nilServer *Server
	if got := nilServer.GetPermissionCache(); got != nil {
		t.Fatalf("(*Server)(nil).GetPermissionCache() = %v, want nil", got)
	}
	if got := nilServer.GetSpecAccessControl(); got != nil {
		t.Fatalf("(*Server)(nil).GetSpecAccessControl() = %v, want nil", got)
	}

	s := NewServer()
	defer s.RequestProcessShutdown("test_complete")

	pcA := NewPermissionCache(nil)
	pcB := NewPermissionCache(nil)
	sacA := NewSpecAccessControl(nil)
	sacB := NewSpecAccessControl(nil)

	const workers = 8
	const iterations = 100
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		workerID := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_access_control_accessors_race", "concurrent access-control getter/setter race").StartSimple(func() {
			defer wg.Done()
			<-start
			for n := 0; n < iterations; n++ {
				switch workerID % 4 {
				case 0:
					switch n % 3 {
					case 0:
						s.SetPermissionCache(pcA)
					case 1:
						s.SetPermissionCache(pcB)
					default:
						s.SetPermissionCache(nil)
					}
				case 1:
					switch n % 3 {
					case 0:
						s.SetSpecAccessControl(sacA)
					case 1:
						s.SetSpecAccessControl(sacB)
					default:
						s.SetSpecAccessControl(nil)
					}
				case 2:
					got := s.GetPermissionCache()
					if got != nil && got != pcA && got != pcB {
						t.Errorf("GetPermissionCache() returned unexpected pointer %p", got)
					}
				default:
					got := s.GetSpecAccessControl()
					if got != nil && got != sacA && got != sacB {
						t.Errorf("GetSpecAccessControl() returned unexpected pointer %p", got)
					}
				}
			}
		})
	}

	close(start)
	wg.Wait()

	s.SetPermissionCache(pcA)
	s.SetSpecAccessControl(sacA)
	if got := s.GetPermissionCache(); got != pcA {
		t.Fatalf("GetPermissionCache() = %v, want %v", got, pcA)
	}
	if got := s.GetSpecAccessControl(); got != sacA {
		t.Fatalf("GetSpecAccessControl() = %v, want %v", got, sacA)
	}
}
