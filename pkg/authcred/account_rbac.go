package authcred

import (
	"slices"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
	"gopkg.in/yaml.v3"
)

// boundAccounts is keyed by account id (closed ACC-* catalog). Backing bytes are the generation.
var boundAccounts stampmemo.View[BoundAccount]

// BoundAccount is the RBAC slice of an ACC-* object needed at auth time.
type BoundAccount struct {
	ID          string
	Roles       []string
	PersonaRef  string
	Persona     string
	PersonaRefs []string
	Permissions []string
}

// LookupBoundAccount loads one ACC-* via the cached listing index.
func LookupBoundAccount(projectRoot, accountID string) (BoundAccount, error) {
	accountID = strings.TrimSpace(accountID)
	if projectRoot == "" || accountID == "" {
		return BoundAccount{}, errfmt.Errorf("unauthorized: account index missing; cannot verify role+persona binding for %s (CRI-ACCOUNT-RBAC-READY)", accountID)
	}
	indexPath := paths.AccountIndexPath(projectRoot)
	mappings := casMappings(projectRoot, indexPath)
	if mappings == nil {
		if accountID == DefaultSwarmWorkerAccount {
			return DefaultSwarmWorkerBoundAccount(), nil
		}
		return BoundAccount{}, errfmt.Errorf("unauthorized: account index missing; cannot verify role+persona binding for %s (CRI-ACCOUNT-RBAC-READY)", accountID)
	}
	if _, ok := mappings[accountID]; !ok {
		if accountID == DefaultSwarmWorkerAccount {
			return DefaultSwarmWorkerBoundAccount(), nil
		}
		return BoundAccount{}, errfmt.Errorf("unauthorized: account %s not found in account index (POL-AGENT-ACCOUNT-LOGIN-001)", accountID)
	}
	raw, ok := casYAML(projectRoot, accountID, indexPath, paths.AccountsDirPath(projectRoot))
	if !ok {
		return BoundAccount{}, errfmt.Errorf("unauthorized: failed to read account %s", accountID)
	}
	bound, err := boundAccounts.Get(projectRoot+"\x00"+accountID, raw, func(raw []byte) (BoundAccount, error) {
		var acc accountPersonaFields
		if err := yaml.Unmarshal(raw, &acc); err != nil {
			return BoundAccount{}, errfmt.Errorf("unauthorized: failed to parse account %s: %w", accountID, err)
		}
		if acc.ID == "" {
			acc.ID = accountID
		}
		return BoundAccount{
			ID:          acc.ID,
			Roles:       acc.Roles,
			PersonaRef:  acc.PersonaRef,
			Persona:     acc.Persona,
			PersonaRefs: acc.PersonaRefs,
			Permissions: acc.Permissions,
		}, nil
	})
	if err != nil {
		return BoundAccount{}, err
	}
	return cloneBoundAccount(bound), nil
}

func cloneBoundAccount(acc BoundAccount) BoundAccount {
	acc.Roles = slices.Clone(acc.Roles)
	acc.PersonaRefs = slices.Clone(acc.PersonaRefs)
	acc.Permissions = slices.Clone(acc.Permissions)
	return acc
}

// DefaultSwarmWorkerPermissions returns the least-privilege permission set for the
// default swarm worker: read access plus writes limited to code, agent tasks, and audit events.
func DefaultSwarmWorkerPermissions() []string {
	return []string{"read:*", PermissionWriteCode, PermissionWriteAgentTask, "write:audit_event"}
}

// DefaultSwarmWorkerBoundAccount returns the default synthetic bound account for DefaultSwarmWorkerAccount.
func DefaultSwarmWorkerBoundAccount() BoundAccount {
	return BoundAccount{
		ID:          DefaultSwarmWorkerAccount,
		Roles:       []string{"swarm_worker"},
		PersonaRef:  "PER-SWARM-WORKER",
		Permissions: DefaultSwarmWorkerPermissions(),
	}
}

// HasAccountInIndex reports whether the given accountID exists in the project's account index.
func HasAccountInIndex(projectRoot, accountID string) bool {
	_, ok := LookupAccountIDInIndex(projectRoot, accountID)
	return ok
}

// AgentSeatRoleID is the scoped non-admin role that `zqk system agent-onboard --seats`
// assigns to per-seat accounts. Those accounts carry roles but no persona_ref.
const AgentSeatRoleID = "ROL-AGENT-SEAT"

// PersonaLessAgentSeatAllowed reports whether a persona-less account may authenticate
// as an onboarded agent seat. Only accounts whose assigned roles include the seat role
// qualify, and only while neither their roles nor their effective permissions grant
// administrative authority. Permissions still come from the assigned roles.
func PersonaLessAgentSeatAllowed(roles, rolePermissions, accountPermissions []string) bool {
	seatRole := false
	for _, role := range roles {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "admin", "rol-admin", "system":
			return false
		}
		if strings.EqualFold(strings.TrimSpace(role), AgentSeatRoleID) {
			seatRole = true
		}
	}
	if !seatRole {
		return false
	}
	for _, perm := range append(append([]string{}, rolePermissions...), accountPermissions...) {
		switch strings.ToLower(strings.TrimSpace(perm)) {
		case "*", "write:*", "delete:*", "admin", "admin:*":
			return false
		}
	}
	return true
}

// LookupAccountIDInIndex returns the canonical account ID stored in the project's
// account index when candidate matches a registered account.
func LookupAccountIDInIndex(projectRoot, candidate string) (string, bool) {
	candidate = strings.TrimSpace(candidate)
	if projectRoot == "" || candidate == "" {
		return "", false
	}
	if candidate == DefaultSwarmWorkerAccount {
		return DefaultSwarmWorkerAccount, true
	}
	indexPath := paths.AccountIndexPath(projectRoot)
	mappings := casMappings(projectRoot, indexPath)
	if mappings == nil {
		return "", false
	}
	for id := range mappings {
		if id == candidate {
			return id, true
		}
	}
	return "", false
}
