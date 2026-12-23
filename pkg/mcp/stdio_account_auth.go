package mcp

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func (s *Server) authProjectRoot() string {
	if s == nil {
		return emptyValue
	}
	if root := strings.TrimSpace(s.GetProjectRoot()); root != emptyValue {
		return root
	}
	if s.initCtx != nil {
		return strings.TrimSpace(s.initCtx.ProjectRoot)
	}
	return emptyValue
}

func isSystemClientID(clientID string) bool {
	return clientID != emptyValue &&
		(strings.HasPrefix(clientID, SystemAccountID) || strings.HasPrefix(clientID, SystemAccountPrefix))
}

func hasInitializedAccountCAS(projectRoot string) bool {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == emptyValue {
		return false
	}
	if fileutil.IsRegularFile(paths.AccountIndexPath(trimmed)) {
		return true
	}
	if fileutil.Exists(paths.AccountsDirPath(trimmed)) {
		return true
	}
	return fileutil.Exists(filepath.Join(trimmed, paths.ProcessDir))
}

// resolveAndVerifyStdioAccount validates a claimed local stdio account against host trust
// (for ACC-SYSTEM) or the project's CAS account/role objects (for all non-system accounts).
// Client-claimed roles and permissions are always discarded and replaced with authoritative data.
func (s *Server) resolveAndVerifyStdioAccount(
	projectRoot, clientID, accountID string,
	accountFromEnv bool,
	clientInfo map[string]any,
	initParams InitializeParams,
) (map[string]any, string, error) {
	delete(clientInfo, clientInfoRoles)
	delete(clientInfo, clientInfoPermissions)

	accountID = strings.TrimSpace(accountID)
	if canon := authcred.CanonicalAccountID(projectRoot, accountID); canon != emptyValue {
		accountID = canon
	}

	if accountID == SystemAccountID {
		trustedHost := accountFromEnv ||
			verifyLocalStdioToken(projectRoot, initParams) ||
			isTrustedStdioClient(initParams.ClientInfo.Name, clientID, s.GetConfig()) ||
			isSystemClientID(clientID)
		if !trustedHost {
			return nil, emptyValue, &JSONRPCError{
				Code:    Unauthenticated,
				Message: "Authentication failed: claiming ACC-SYSTEM on local stdio requires a trusted client, stdio token, or host environment",
			}
		}
		clientInfo[clientInfoAccountID] = SystemAccountID
		return clientInfo, SystemAccountID, nil
	}

	if !hasInitializedAccountCAS(projectRoot) {
		clientInfo[clientInfoAccountID] = accountID
		return clientInfo, accountID, nil
	}

	resolvedID, roles, permissions, err := s.verifyActiveStdioCASAccount(accountID, projectRoot)
	if err != nil {
		return nil, emptyValue, &JSONRPCError{
			Code:    Unauthenticated,
			Message: fmt.Sprintf("Authentication failed: %v", err),
		}
	}

	clientInfo[clientInfoAccountID] = resolvedID
	clientInfo[clientInfoRoles] = stringsToAnySlice(roles)
	if len(permissions) > 0 {
		clientInfo[clientInfoPermissions] = stringsToAnySlice(permissions)
	}
	return clientInfo, resolvedID, nil
}

// verifyActiveStdioCASAccount loads an account from project CAS, verifies it is active,
// non-revoked, and RBAC-ready, and derives authoritative roles and permissions.
func (s *Server) verifyActiveStdioCASAccount(accountID, projectRoot string) (string, []string, []string, error) {
	accountObj, err := s.loadAccountObject(accountID, projectRoot)
	if err != nil || accountObj == nil {
		return emptyValue, nil, nil, fmt.Errorf("account %q not found in project CAS", accountID)
	}
	if kind, ok := accountObj[objects.FieldKeyKind].(string); ok && kind != emptyValue && kind != "account" {
		return emptyValue, nil, nil, fmt.Errorf("account %q does not reference an account object", accountID)
	}
	status, ok := accountObj[objects.FieldKeyStatus].(string)
	if !ok || !strings.EqualFold(strings.TrimSpace(status), objects.ObjectStatusActive) {
		return emptyValue, nil, nil, fmt.Errorf("account %q is not active", accountID)
	}
	if revoked, ok := accountObj[objects.FieldKeyRevoked].(bool); ok && revoked {
		return emptyValue, nil, nil, fmt.Errorf("account %q is revoked", accountID)
	}

	resolvedID, _ := accountObj[objects.FieldKeyID].(string)
	resolvedID = strings.TrimSpace(resolvedID)
	if resolvedID == emptyValue {
		resolvedID = authcred.CanonicalAccountID(projectRoot, accountID)
	}
	if resolvedID == emptyValue {
		return emptyValue, nil, nil, fmt.Errorf("account %q is missing canonical account id", accountID)
	}

	roles, accountPerms := extractRolesAndPermissions(accountObj)
	rolePerms := authcred.PermissionsForAssignedRoles(authcred.NewDiskSeatDirectory(projectRoot), roles)
	boundPersona := extractBoundPersonaFromAccount(accountObj)
	if len(roles) == 0 || (boundPersona == emptyValue && !authcred.PersonaLessAgentSeatAllowed(roles, rolePerms, accountPerms)) {
		return emptyValue, nil, nil, fmt.Errorf("account %q is not RBAC-ready (need roles and persona_ref or scoped agent seat role)", resolvedID)
	}

	permissions := rolePerms
	if len(permissions) == 0 {
		permissions = accountPerms
	}
	return resolvedID, roles, permissions, nil
}

func extractBoundPersonaFromAccount(accountObj map[string]any) string {
	for _, key := range []string{objects.FieldKeyPersonaRef, "persona"} {
		if val, ok := accountObj[key].(string); ok && strings.TrimSpace(val) != emptyValue {
			return strings.TrimSpace(val)
		}
	}
	switch refs := accountObj["persona_refs"].(type) {
	case []any:
		for _, ref := range refs {
			if val, ok := ref.(string); ok && strings.TrimSpace(val) != emptyValue {
				return strings.TrimSpace(val)
			}
		}
	case []string:
		for _, ref := range refs {
			if strings.TrimSpace(ref) != emptyValue {
				return strings.TrimSpace(ref)
			}
		}
	}
	return emptyValue
}

func hasAnyWritePermission(secCtx *pkgctx.SecurityContext) bool {
	if secCtx == nil {
		return false
	}
	if slices.Contains(secCtx.Roles, "admin") {
		return true
	}
	return slices.Contains(secCtx.Permissions, "*") ||
		slices.Contains(secCtx.Permissions, "write:*") ||
		slices.ContainsFunc(secCtx.Permissions, func(perm string) bool {
			return strings.HasPrefix(perm, "write:")
		})
}
