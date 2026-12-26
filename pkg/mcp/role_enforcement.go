package mcp

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NotificationSender is an interface for sending notifications
// This allows role enforcement to send helpful messages without directly depending on Server
type NotificationSender interface {
	SendMessageToClient(message string, messageType string, priority string) error
	SendLogMessage(level LogLevel, message string, fields map[string]any) error
	SendCriticalError(err error, severity string, category string, message string, instructions []string, fields map[string]any, clientID string, suppressNotification bool) error
}

var (
	roleEnforcementsTotal atomic.Int64
	roleOverridesTotal    atomic.Int64
	roleErrorsTotal       atomic.Int64
)

// GetRoleEnforcementStats returns lifetime counters for role enforcements, role overrides, and enforcement errors.
func GetRoleEnforcementStats() (enforcements, overrides, errors int64) {
	return roleEnforcementsTotal.Load(), roleOverridesTotal.Load(), roleErrorsTotal.Load()
}

// enforceRoleEnforcement applies role enforcement rules from config
// This ensures AI agents can only use roles that are allowed/enforced
// If notificationSender is provided, it will send helpful notifications on account lookup failures
func enforceRoleEnforcement(clientInfo map[string]any, config *ServerConfig, projectRoot string, notificationSender NotificationSender) (map[string]any, error) {
	if config == nil || config.MCPServer.Security.EnforcedRole == emptyValue && len(config.MCPServer.Security.AllowedRoles) == 0 && !config.MCPServer.Security.EnforceAccountRoles {
		return clientInfo, nil
	}
	roleEnforcementsTotal.Add(1)

	accountID := ExtractAccountID(clientInfo)
	currentRoles := extractRoleEnforcementRoles(clientInfo)

	// Rule 1: Enforced role (overrides everything)
	if config.MCPServer.Security.EnforcedRole != emptyValue {
		clientInfo[objects.FieldKeyRoles] = []any{config.MCPServer.Security.EnforcedRole}
		roleOverridesTotal.Add(1)
		return clientInfo, nil
	}

	// Rule 2: Enforce account roles and permissions (if account_id provided and enforce_account_roles is true)
	if config.MCPServer.Security.EnforceAccountRoles && accountID != emptyValue {
		return enforceAccountRolesRule(clientInfo, accountID, projectRoot, currentRoles, notificationSender)
	}

	// Rule 3: Allowed roles whitelist
	if len(config.MCPServer.Security.AllowedRoles) > 0 {
		return enforceAllowedRolesRule(clientInfo, currentRoles, config.MCPServer.Security.AllowedRoles)
	}

	return clientInfo, nil
}

func extractRoleEnforcementRoles(clientInfo map[string]any) []string {
	switch v := clientInfo[objects.FieldKeyRoles].(type) {
	case []any:
		var roles []string
		for _, r := range v {
			if role, ok := r.(string); ok {
				roles = append(roles, role)
			}
		}
		return roles
	case []string:
		return v
	case string:
		roles := strings.Split(v, ",")
		for i, r := range roles {
			roles[i] = strings.TrimSpace(r)
		}
		return roles
	default:
		return nil
	}
}

func filterMatchingRoles(currentRoles, allowedSet []string) []string {
	matched := make([]string, 0)
	for _, role := range currentRoles {
		for _, candidate := range allowedSet {
			if role == candidate {
				matched = append(matched, role)
				break
			}
		}
	}
	return matched
}

func enforceAccountRolesRule(clientInfo map[string]any, accountID, projectRoot string, currentRoles []string, notificationSender NotificationSender) (map[string]any, error) {
	accountRoles, accountPerms, err := getAccountRolesAndPermissions(accountID, projectRoot)
	if err != nil {
		roleErrorsTotal.Add(1)
		notifyAccountLookupFailure(notificationSender, accountID, err)
		return nil, errfmt.Errorf("account lookup failed for %s (enforce_account_roles fail-closed): %w", formatDisplayAccountID(accountID), err)
	}

	allowedRoles := filterMatchingRoles(currentRoles, accountRoles)
	if len(allowedRoles) == 0 {
		allowedRoles = accountRoles
	}
	clientInfo[objects.FieldKeyRoles] = stringsToAnySlice(allowedRoles)

	finalPermissions, err := resolveAccountEnforcementPermissions(accountID, projectRoot, allowedRoles, accountPerms)
	if err != nil {
		return nil, err
	}
	clientInfo[objects.FieldKeyPermissions] = stringsToAnySlice(finalPermissions)
	return clientInfo, nil
}

func resolveAccountEnforcementPermissions(accountID, projectRoot string, allowedRoles, accountPerms []string) ([]string, error) {
	if len(allowedRoles) == 0 {
		if len(accountPerms) == 0 {
			roleErrorsTotal.Add(1)
			return nil, errfmt.Errorf("account %s has no roles and no explicit permissions - permissions are required when no roles are assigned", accountID)
		}
		return accountPerms, nil
	}

	rolePerms, err := getPermissionsFromRoles(allowedRoles, projectRoot)
	if err != nil {
		roleErrorsTotal.Add(1)
		return nil, errfmt.Errorf("failed to load permissions for roles %v: %w", allowedRoles, err)
	}
	if len(rolePerms) > 0 {
		return rolePerms, nil
	}
	if len(accountPerms) > 0 {
		return accountPerms, nil
	}
	roleErrorsTotal.Add(1)
	return nil, errfmt.Errorf("account %s has roles %v but roles have no permissions defined, and account has no explicit permissions", accountID, allowedRoles)
}

func formatDisplayAccountID(accountID string) string {
	if strings.HasPrefix(accountID, "account-") && !strings.HasPrefix(accountID, "account:") {
		return fmt.Sprintf("account:%s", strings.TrimPrefix(accountID, "account-"))
	}
	return accountID
}

func notifyAccountLookupFailure(notificationSender NotificationSender, accountID string, err error) {
	if notificationSender == nil {
		return
	}
	displayAccountID := formatDisplayAccountID(accountID)
	expectedFilename := fmt.Sprintf("%s.yaml", displayAccountID)
	if strings.HasPrefix(displayAccountID, "account:") {
		expectedFilename = fmt.Sprintf("account-%s.yaml", strings.TrimPrefix(displayAccountID, "account:"))
	}
	accountYAMLPath := filepath.ToSlash(filepath.Join(paths.ProcessAccountsDir, expectedFilename))
	message := fmt.Sprintf(
		"Account lookup failed for '%s' (fail-closed). Expected account object at '%s'.\n\n"+
			"Create the account (CLI: `%s object create account` or MCP create tools), then re-initialize with account_id.\n"+
			"Do not continue with client-claimed permissions.",
		displayAccountID, accountYAMLPath,
		GetCommandPath("object create account"),
	)
	logging.LogSwallowedError(notificationSender.SendMessageToClient(message, "account_lookup_failed", "high"))
	logging.LogSwallowedError(notificationSender.SendLogMessage(LogLevelWarn, fmt.Sprintf("Account lookup failed (fail-closed): %s", err.Error()), map[string]any{
		clientInfoAccountID: displayAccountID,
		"expected_filename": expectedFilename,
		"error":             err.Error(),
	}))
}

func enforceAllowedRolesRule(clientInfo map[string]any, currentRoles, allowed []string) (map[string]any, error) {
	allowedRoles := filterMatchingRoles(currentRoles, allowed)
	if len(allowedRoles) == 0 {
		roleErrorsTotal.Add(1)
		return nil, errfmt.Errorf("none of the provided roles are allowed. Allowed roles: %v", allowed)
	}
	clientInfo[objects.FieldKeyRoles] = stringsToAnySlice(allowedRoles)
	return clientInfo, nil
}

// getAccountRolesAndPermissions loads an account object and returns its roles and permissions
// This is the secure way to get account permissions - they come from the account object, not from client claims
func getAccountRolesAndPermissions(accountID, projectRoot string) (roles, permissions []string, err error) {
	if projectRoot == emptyValue {
		return nil, nil, errfmt.Errorf("project root not available")
	}
	if canon := authcred.CanonicalAccountID(projectRoot, accountID); canon != "" {
		accountID = canon
	}
	acc, err := authcred.LookupBoundAccount(projectRoot, accountID)
	if err != nil {
		return nil, nil, errfmt.Errorf("account not found: %s", accountID)
	}
	return acc.Roles, acc.Permissions, nil
}

func getPermissionsFromRoles(roleIDs []string, projectRoot string) ([]string, error) {
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root not available")
	}
	result := authcred.PermissionsForAssignedRoles(authcred.NewDiskSeatDirectory(projectRoot), roleIDs)
	if len(roleIDs) > 0 && len(result) == 0 {
		return nil, errfmt.Errorf("no permissions found for roles %v - roles may not exist or have no permissions defined", roleIDs)
	}
	return result, nil
}

func validateRolesAgainstSystem(roles []string, projectRoot string) error {
	if projectRoot == emptyValue {
		return nil
	}
	catalog := authcred.NewDiskSeatDirectory(projectRoot).Roles()
	if len(catalog) == 0 {
		return nil
	}
	for _, role := range roles {
		ok := false
		for _, rec := range catalog {
			if rec.Matches(role) {
				ok = true
				break
			}
		}
		if !ok {
			return errfmt.Errorf("role '%s' does not exist in the system", role)
		}
	}
	return nil
}
