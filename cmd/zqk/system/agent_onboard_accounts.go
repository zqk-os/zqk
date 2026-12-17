package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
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

func resolveOnboardSeatNames(projectRoot string, explicit []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(raw string) {
		slug := sanitizeSeatSlug(raw)
		if slug == emptyValue {
			return
		}
		if _, exists := seen[slug]; exists {
			return
		}
		seen[slug] = struct{}{}
		out = append(out, slug)
	}

	if len(explicit) > 0 {
		for _, s := range explicit {
			add(s)
		}
		return out
	}

	// Preserve previously provisioned seat names on idempotent re-runs.
	if existing, err := loadAgentSeatsState(projectRoot); err == nil {
		for _, seat := range existing.Seats {
			add(seat.SeatName)
		}
	}
	// Include any live swarm peer seats registered in .zqk/state/peer_seats.json.
	if peerSeats, err := agentfeed.LoadPeerSeats(projectRoot); err == nil {
		peerIDs := make([]string, 0, len(peerSeats.Seats))
		for id := range peerSeats.Seats {
			peerIDs = append(peerIDs, id)
		}
		sort.Strings(peerIDs)
		for _, id := range peerIDs {
			add(id)
		}
	}
	// Include active agent seat from environment when present.
	if envSeat := strings.TrimSpace(zqkenv.AgentID().Get()); envSeat != emptyValue {
		add(envSeat)
	}
	if len(out) == 0 {
		add("seat-1")
		add("seat-2")
	}
	return out
}

func loadAgentSeatsState(projectRoot string) (AgentSeatsState, error) {
	data, err := fileutil.ReadFile(agentSeatsStatePath(projectRoot))
	if err != nil {
		return AgentSeatsState{}, err
	}
	var state AgentSeatsState
	if err := json.Unmarshal(data, &state); err != nil {
		return AgentSeatsState{}, err
	}
	return state, nil
}

func ensureScopedAgentSeatRole(
	createCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	now string,
) (bool, error) {
	existingRole, rerr := sp.Read(createCtx, secCtx, defaultAgentSeatRoleID)
	if rerr != nil || existingRole == nil {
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
				return false, fmt.Errorf("create agent seat role %s: %w", defaultAgentSeatRoleID, cerr)
			}
			return false, nil
		}
		return true, nil
	}

	perms := extractStringSlice(existingRole[objects.FieldKeyPermissions])
	if slices.Contains(perms, "write:*") || slices.Contains(perms, "*") || len(perms) == 0 {
		updated := cloneStringAnyMap(existingRole)
		updated[objects.FieldKeyPermissions] = append([]string(nil), defaultAgentSeatPermissions...)
		updated[objects.FieldKeyUpdatedAt] = now
		updated[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
		if uerr := sp.Update(createCtx, secCtx, defaultAgentSeatRoleID, updated); uerr != nil {
			return false, fmt.Errorf("converge agent seat role %s: %w", defaultAgentSeatRoleID, uerr)
		}
	}
	return false, nil
}

func ensureScopedAgentSeatAccount(
	createCtx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	slug, now string,
) (AgentSeatBinding, bool, error) {
	accountID := "ACC-AGENT-" + strings.ToUpper(strings.ReplaceAll(slug, "_", "-"))
	username := "agent-" + slug
	if len(username) > 32 {
		username = username[:32]
	}
	email := fmt.Sprintf("%s@agent.zqk.local", username)
	binding := AgentSeatBinding{
		SeatName:  slug,
		AccountID: accountID,
		RoleID:    defaultAgentSeatRoleID,
		Email:     email,
	}

	existingAcc, rerr := sp.Read(createCtx, secCtx, accountID)
	if rerr != nil || existingAcc == nil {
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
				return binding, false, fmt.Errorf("create agent seat account %s: %w", accountID, cerr)
			}
			return binding, false, nil
		}
		return binding, true, nil
	}

	roles := extractStringSlice(existingAcc[objects.FieldKeyRoles])
	if slices.Contains(roles, "admin") || !slices.Contains(roles, defaultAgentSeatRoleID) {
		updated := cloneStringAnyMap(existingAcc)
		updated[objects.FieldKeyRoles] = []string{defaultAgentSeatRoleID}
		updated[objects.FieldKeyUpdatedAt] = now
		updated[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
		if uerr := sp.Update(createCtx, secCtx, accountID, updated); uerr != nil {
			return binding, false, fmt.Errorf("converge agent seat account %s: %w", accountID, uerr)
		}
	}
	return binding, false, nil
}

func reconcileActiveAgentSessions(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
	bindings []AgentSeatBinding,
	now string,
) {
	if sp == nil || len(bindings) == 0 {
		return
	}
	res, err := sp.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindZqkSession})
	if err != nil || res == nil {
		return
	}
	bySlug := make(map[string]AgentSeatBinding, len(bindings))
	for _, b := range bindings {
		bySlug[sanitizeSeatSlug(b.SeatName)] = b
	}
	fallback := bindings[0]

	for _, sess := range res.Objects {
		if !isActiveAgentSession(sess) {
			continue
		}
		accID := objects.GetString(sess, objects.FieldKeyAccountID)
		if accountHasWriteStar(ctx, accID, sp) == emptyValue {
			continue
		}
		target := fallback
		if agentSlug := sanitizeSeatSlug(objects.GetString(sess, objects.FieldKeyAgentID)); agentSlug != emptyValue {
			if matched, ok := bySlug[agentSlug]; ok {
				target = matched
			}
		}
		updated := cloneStringAnyMap(sess)
		updated[objects.FieldKeyAccountID] = target.AccountID
		updated[objects.FieldKeyRoles] = []string{target.RoleID}
		updated[objects.FieldKeyUpdatedAt] = now
		updated[objects.FieldKeyUpdatedBy] = pkgctx.SystemAccountID
		sessID := objects.GetString(sess, objects.FieldKeyID)
		if sessID == emptyValue {
			continue
		}
		if uerr := sp.Update(ctx, secCtx, sessID, updated); uerr != nil {
			continue
		}
	}
}

func cloneStringAnyMap(src map[string]any) map[string]any {
	cp := make(map[string]any, len(src)+4)
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

func writeAgentSeatsState(projectRoot, now string, bindings []AgentSeatBinding) error {
	statePath := agentSeatsStatePath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(statePath), paths.DirPerm755); err != nil {
		return fmt.Errorf("create agent seats state dir: %w", err)
	}
	state := AgentSeatsState{
		UpdatedAt: now,
		Seats:     bindings,
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal agent seats state: %w", err)
	}
	if err := fileutil.WriteSecureFile(statePath, append(data, '\n')); err != nil {
		return fmt.Errorf("write agent seats state: %w", err)
	}
	return nil
}

// EnsurePerSeatAgentAccounts creates or converges the scoped non-admin agent role
// (ROL-AGENT-SEAT) and one non-admin account per seat, reconciles active agent sessions
// seated on write:* accounts, and persists seat bindings to .zqk/state/agent_seats.json.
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
	resolvedSeats := resolveOnboardSeatNames(projectRoot, seatNames)

	secCtx := pkgctx.NewSystemSecurityContext()
	createCtx := pkgctx.WithPromoteOnCreate(ctx)
	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Ensure scoped non-admin role ROL-AGENT-SEAT exists and is free of write:*.
	roleCreated, err := ensureScopedAgentSeatRole(createCtx, secCtx, sp, now)
	if err != nil {
		return nil, nil, err
	}
	if roleCreated {
		createdRoles = append(createdRoles, defaultAgentSeatRoleID)
	}

	// 2. Ensure one non-admin account per seat (idempotent convergence).
	bindings := make([]AgentSeatBinding, 0, len(resolvedSeats))
	for _, slug := range resolvedSeats {
		binding, accCreated, accErr := ensureScopedAgentSeatAccount(createCtx, secCtx, sp, slug, now)
		if accErr != nil {
			return createdAccounts, createdRoles, accErr
		}
		if accCreated {
			createdAccounts = append(createdAccounts, binding.AccountID)
		}
		bindings = append(bindings, binding)
	}

	// 3. Persist seat bindings to .zqk/state/agent_seats.json.
	if err := writeAgentSeatsState(projectRoot, now, bindings); err != nil {
		return createdAccounts, createdRoles, err
	}

	// 4. Reconcile any active agent_worker zqk_session seated on a write:* account.
	reconcileActiveAgentSessions(createCtx, secCtx, sp, bindings, now)

	if logger != nil && (len(createdAccounts) > 0 || len(createdRoles) > 0) {
		logging.Fluent(logger).Info("Provisioned per-seat non-admin agent accounts").
			Int("accounts_created", len(createdAccounts)).
			Int("roles_created", len(createdRoles)).
			Log()
	}

	return createdAccounts, createdRoles, nil
}
