package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	defaultAgentSeatRoleID   = "ROL-AGENT-SEAT"
	defaultAgentSeatRoleSlug = "agent_seat"
	agentSeatsStateFileName  = "agent_seats.json"
)

// defaultAgentSeatPermissions grants scoped non-admin permissions to onboarded agent seats.
// Explicitly excludes write:*, delete:*, and admin wildcard privileges.
var defaultAgentSeatPermissions = []string{
	"read:*",
	"write:backlog_item",
	"write:requirement",
	"write:criteria",
	"write:test_case",
	"write:agent_feed",
	"write:zqk_session",
	"write:code_reference",
	"write:change_journal_entry",
	"write:audit_event",
	"execute:scheduler_job",
}

// AgentSeatBinding records a per-seat non-admin account created by system agent-onboard.
type AgentSeatBinding struct {
	SeatName  string `json:"seat_name"`
	AccountID string `json:"account_id"`
	RoleID    string `json:"role_id"`
	Email     string `json:"email"`
}

// AgentSeatsState is persisted to .zqk/state/agent_seats.json during agent-onboard.
type AgentSeatsState struct {
	UpdatedAt string             `json:"updated_at"`
	Seats     []AgentSeatBinding `json:"seats"`
}

func agentSeatsStatePath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, agentSeatsStateFileName)
}

func parseOnboardSeatsFlag(raw string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, part := range strings.Split(raw, ",") {
		slug := sanitizeSeatSlug(part)
		if slug == emptyValue {
			continue
		}
		if _, ok := seen[slug]; ok {
			continue
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}
	return out
}

func sanitizeSeatSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else if c == ' ' || c == '.' || c == '/' {
			b.WriteByte('-')
		}
	}
	slug := strings.Trim(b.String(), "-_")
	if len(slug) > 24 {
		slug = slug[:24]
	}
	return slug
}

// EnsurePerSeatAgentAccounts creates the scoped non-admin agent role (ROL-AGENT-SEAT) and
// one non-admin account per seat (defaulting to two seats when seatNames is empty), persisting
// the seat bindings to .zqk/state/agent_seats.json so agents stop seating on ACC-SYSTEM.
func EnsurePerSeatAgentAccounts(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	seatNames []string,
	logger logging.Logger,
) (createdAccounts []string, createdRoles []string, err error) {
	if projectRoot == emptyValue {
		return nil, nil, fmt.Errorf("project root is required")
	}
	if sp == nil {
		var initErr error
		sp, _, initErr = initSeedingStorage(ctx, projectRoot, "per-seat agent accounts")
		if initErr != nil {
			return nil, nil, initErr
		}
	}
	if len(seatNames) == 0 {
		seatNames = []string{"seat-1", "seat-2"}
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	createCtx := pkgctx.WithPromoteOnCreate(ctx)
	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Ensure scoped non-admin role ROL-AGENT-SEAT exists.
	if existingRole, rerr := sp.Read(createCtx, secCtx, defaultAgentSeatRoleID); rerr != nil || existingRole == nil {
		roleObj := map[string]any{
			objects.FieldKeyID:            defaultAgentSeatRoleID,
			objects.FieldKeyKind:          objects.KindRole,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyStatus:        "active",
			objects.FieldKeyTitle:         "Scoped Agent Seat Role",
			objects.FieldKeyDescription:   "Non-admin scoped role for onboarded agent seats (no write:* or delete:*).",
			"role_id":                     defaultAgentSeatRoleSlug,
			"influence_level":             "automation",
			objects.FieldKeyPermissions:   append([]string(nil), defaultAgentSeatPermissions...),
			objects.FieldKeyCreatedAt:     now,
			objects.FieldKeyUpdatedAt:     now,
			objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
			objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
		}
		if cerr := sp.Create(createCtx, secCtx, roleObj); cerr != nil {
			if !strings.Contains(strings.ToLower(cerr.Error()), "already exists") {
				return nil, nil, fmt.Errorf("create agent seat role %s: %w", defaultAgentSeatRoleID, cerr)
			}
		} else {
			createdRoles = append(createdRoles, defaultAgentSeatRoleID)
		}
	}

	// 2. Ensure one non-admin account per seat.
	bindings := make([]AgentSeatBinding, 0, len(seatNames))
	for _, rawSeat := range seatNames {
		slug := sanitizeSeatSlug(rawSeat)
		if slug == emptyValue {
			continue
		}
		accountID := "ACC-AGENT-" + strings.ToUpper(strings.ReplaceAll(slug, "_", "-"))
		username := "agent-" + slug
		if len(username) > 32 {
			username = username[:32]
		}
		email := fmt.Sprintf("%s@agent.zqk.local", username)

		if existingAcc, rerr := sp.Read(createCtx, secCtx, accountID); rerr != nil || existingAcc == nil {
			accObj := map[string]any{
				objects.FieldKeyID:            accountID,
				objects.FieldKeyKind:          objects.KindAccount,
				objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
				objects.FieldKeyStatus:        "active",
				objects.FieldKeyTitle:         fmt.Sprintf("Agent Seat (%s)", slug),
				"username":                    username,
				"display_name":                fmt.Sprintf("ZQK Agent (%s)", slug),
				"email":                       email,
				objects.FieldKeyRoles:         []string{defaultAgentSeatRoleID},
				objects.FieldKeyCreatedAt:     now,
				objects.FieldKeyUpdatedAt:     now,
				objects.FieldKeyCreatedBy:     pkgctx.SystemAccountID,
				objects.FieldKeyUpdatedBy:     pkgctx.SystemAccountID,
			}
			if cerr := sp.Create(createCtx, secCtx, accObj); cerr != nil {
				if !strings.Contains(strings.ToLower(cerr.Error()), "already exists") {
					return createdAccounts, createdRoles, fmt.Errorf("create agent seat account %s: %w", accountID, cerr)
				}
			} else {
				createdAccounts = append(createdAccounts, accountID)
			}
		}

		bindings = append(bindings, AgentSeatBinding{
			SeatName:  slug,
			AccountID: accountID,
			RoleID:    defaultAgentSeatRoleID,
			Email:     email,
		})
	}

	// 3. Persist seat bindings to .zqk/state/agent_seats.json.
	statePath := agentSeatsStatePath(projectRoot)
	if mkErr := fileutil.MkdirAll(filepath.Dir(statePath), paths.DirPerm755); mkErr == nil {
		state := AgentSeatsState{
			UpdatedAt: now,
			Seats:     bindings,
		}
		if data, mErr := json.MarshalIndent(state, "", "  "); mErr == nil {
			_ = fileutil.WriteSecureFile(statePath, append(data, '\n'))
		}
	}

	if logger != nil && (len(createdAccounts) > 0 || len(createdRoles) > 0) {
		logging.Fluent(logger).Info("Provisioned per-seat non-admin agent accounts").
			Int("accounts_created", len(createdAccounts)).
			Int("roles_created", len(createdRoles)).
			Log()
	}

	return createdAccounts, createdRoles, nil
}
