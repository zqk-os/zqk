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

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

const (
	defaultAgentSeatRoleID   = "ROL-AGENT-SEAT"
	defaultAgentSeatRoleSlug = "agent_seat"
	agentSeatsStateFileName  = "agent_seats.json"
	stagePerSeatAccounts     = "per_seat_accounts"

	permReadStar   = "read:*"
	permWriteStar  = "write:*"
	permDeleteStar = "delete:*"
	permWildcard   = "*"
)

// defaultAgentSeatPermissions grants scoped non-admin permissions to onboarded agent seats.
// Explicitly excludes write:*, delete:*, and admin wildcard privileges.
var defaultAgentSeatPermissions = []string{
	permReadStar,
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

// PerSeatAccountsReport is the dry-run/apply report for scoped non-admin per-seat accounts.
type PerSeatAccountsReport struct {
	DryRun      bool               `json:"dry_run"`
	RoleID      string             `json:"role_id"`
	Permissions []string           `json:"permissions"`
	Accounts    []AgentSeatBinding `json:"accounts"`
	WriteStar   bool               `json:"write_star"`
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
	return zqksession.NormalizeSeatSlug(raw)
}

func seatAccountIDForSlug(slug string) string {
	return "ACC-AGENT-" + strings.ToUpper(strings.ReplaceAll(slug, "_", "-"))
}

func seatUsernameForSlug(slug string) string {
	username := "agent-" + slug
	if len(username) > 32 {
		return username[:32]
	}
	return username
}

func seatAccountEmailForSlug(slug string) string {
	return fmt.Sprintf("%s@agent.zqk.local", seatUsernameForSlug(slug))
}

func rolePermissionsHaveWriteStar(perms []string) bool {
	return slices.Contains(perms, permWriteStar) || slices.Contains(perms, permWildcard)
}

// PlanPerSeatAgentAccounts returns a non-mutating dry-run plan of ACC-AGENT-<SEAT>
// accounts under ROL-AGENT-SEAT with scoped permissions (no write:*).
func PlanPerSeatAgentAccounts(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	seatNames []string,
) PerSeatAccountsReport {
	return perSeatAccountsReportForSeats(resolveOnboardSeatNames(ctx, projectRoot, sp, seatNames))
}

func perSeatAccountsReportForSeats(resolved []string) PerSeatAccountsReport {
	bindings := make([]AgentSeatBinding, 0, len(resolved))
	for _, slug := range resolved {
		bindings = append(bindings, AgentSeatBinding{
			SeatName:  slug,
			AccountID: seatAccountIDForSlug(slug),
			RoleID:    defaultAgentSeatRoleID,
			Email:     seatAccountEmailForSlug(slug),
		})
	}
	perms := append([]string(nil), defaultAgentSeatPermissions...)
	return PerSeatAccountsReport{
		DryRun:      true,
		RoleID:      defaultAgentSeatRoleID,
		Permissions: perms,
		Accounts:    bindings,
		WriteStar:   rolePermissionsHaveWriteStar(perms),
	}
}

// onboardSeatPlan is the per-seat account plan agent-onboard resolves once, before any apply
// mutation, so dry-run and apply provision and report the same seat names (#3575).
type onboardSeatPlan struct {
	Seats   []string
	Skipped bool
}

// planOnboardSeats resolves per-seat account names. Explicit --seats are always honoured
// (#3118); without them, --skip-seat provisions no per-seat accounts (#3575).
func planOnboardSeats(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider, explicit []string, skipSeat bool) onboardSeatPlan {
	if skipSeat && len(explicit) == 0 {
		return onboardSeatPlan{Skipped: true}
	}
	return onboardSeatPlan{Seats: resolveOnboardSeatNames(ctx, projectRoot, sp, explicit)}
}

// attachOnboardSeatPlanStage reports the per_seat_accounts stage identically for dry-run and apply.
func attachOnboardSeatPlanStage(res *agentonboard.Result, plan onboardSeatPlan, dryRun bool) {
	report := perSeatAccountsReportForSeats(plan.Seats)
	report.DryRun = dryRun
	attachPerSeatAccountsStage(res, report)
	if plan.Skipped {
		stage := res.Stages[stagePerSeatAccounts]
		stage.Status = agentonboard.StageSkipped
		stage.Detail["reason"] = "--skip-seat without --seats"
		res.Stages[stagePerSeatAccounts] = stage
	}
	markPerSeatAccountsFailure(res)
}

// provisionOnboardPerSeatAccounts creates the planned per-seat accounts on apply.
// --skip-seat skips the default seating seed; explicit --seats are still provisioned
// (issue #3118), and without --seats no per-seat accounts are created (issue #3575).
func provisionOnboardPerSeatAccounts(
	cmd *cobra.Command,
	root string,
	proc *cli.Processor,
	plan onboardSeatPlan,
	logger logging.Logger,
	res *agentonboard.Result,
) {
	if plan.Skipped || len(plan.Seats) == 0 {
		return
	}
	if _, _, err := EnsurePerSeatAgentAccounts(cmd.Context(), root, proc.Storage(), plan.Seats, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to provision per-seat non-admin agent accounts during agent-onboard").WithError(err).Log()
		res.Warnings = append(res.Warnings, perSeatAccountsFailurePrefix+err.Error())
	}
}

const perSeatAccountsFailurePrefix = "failed to provision per-seat agent accounts: "

func markPerSeatAccountsFailure(res *agentonboard.Result) {
	if res == nil {
		return
	}
	stage, ok := res.Stages[stagePerSeatAccounts]
	if !ok {
		return
	}
	for _, warning := range res.Warnings {
		if strings.HasPrefix(warning, perSeatAccountsFailurePrefix) {
			stage.Status = agentonboard.StageWarn
			stage.Error = strings.TrimPrefix(warning, perSeatAccountsFailurePrefix)
			res.Stages[stagePerSeatAccounts] = stage
			return
		}
	}
}

func attachPerSeatAccountsStage(res *agentonboard.Result, report PerSeatAccountsReport) {
	if res == nil {
		return
	}
	if res.Stages == nil {
		res.Stages = make(map[string]agentonboard.StageResult)
	}
	accounts := make([]map[string]string, 0, len(report.Accounts))
	accountIDs := make([]string, 0, len(report.Accounts))
	for _, binding := range report.Accounts {
		accounts = append(accounts, map[string]string{
			"seat_name":  binding.SeatName,
			"account_id": binding.AccountID,
			"role_id":    binding.RoleID,
			"email":      binding.Email,
		})
		accountIDs = append(accountIDs, binding.AccountID)
	}
	res.Stages[stagePerSeatAccounts] = agentonboard.StageResult{
		Status: agentonboard.StageOK,
		Detail: map[string]any{
			"dry_run":     report.DryRun,
			"role_id":     report.RoleID,
			"permissions": append([]string(nil), report.Permissions...),
			"accounts":    accounts,
			"account_ids": accountIDs,
			"write_star":  report.WriteStar,
		},
	}
}

func resolveOnboardSeatNames(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	explicit []string,
) []string {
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
	// Include any live swarm peer seats registered in .zqk/state/mesh/peer_seats.json.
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
	// Include seat IDs observed on active agent_worker sessions in storage.
	if sp != nil {
		secCtx := pkgctx.NewSystemSecurityContext()
		filter := storage.ListFilter{
			Kind:    objects.KindZqkSession,
			Filters: map[string]any{objects.FieldKeyStatus: zqksession.StatusActive},
		}
		if res, err := sp.List(ctx, secCtx, nil, filter); err == nil && res != nil {
			sessionAgents := make([]string, 0)
			for _, sess := range res.Objects {
				if !isActiveAgentSession(sess) {
					continue
				}
				if aid := strings.TrimSpace(objects.GetString(sess, objects.FieldKeyAgentID)); aid != emptyValue {
					sessionAgents = append(sessionAgents, aid)
				}
			}
			sort.Strings(sessionAgents)
			for _, aid := range sessionAgents {
				add(aid)
			}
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
	if rolePermissionsHaveWriteStar(perms) || len(perms) == 0 {
		updates := map[string]any{
			objects.FieldKeyPermissions: append([]string(nil), defaultAgentSeatPermissions...),
		}
		if uerr := sp.Update(createCtx, secCtx, defaultAgentSeatRoleID, updates); uerr != nil {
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
	accountID := seatAccountIDForSlug(slug)
	username := seatUsernameForSlug(slug)
	email := seatAccountEmailForSlug(slug)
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
		updates := map[string]any{
			objects.FieldKeyRoles: []string{defaultAgentSeatRoleID},
		}
		if uerr := sp.Update(createCtx, secCtx, accountID, updates); uerr != nil {
			return binding, false, fmt.Errorf("converge agent seat account %s: %w", accountID, uerr)
		}
	}
	return binding, false, nil
}

func reconcileActiveAgentSessions(
	ctx context.Context,
	secCtx *pkgctx.SecurityContext,
	sp storage.ObjectStorageProvider,
) {
	if sp == nil {
		return
	}
	filter := storage.ListFilter{
		Kind:    objects.KindZqkSession,
		Filters: map[string]any{objects.FieldKeyStatus: zqksession.StatusActive},
	}
	res, err := sp.List(ctx, secCtx, nil, filter)
	if err != nil || res == nil {
		return
	}

	// zqk_session.account_id is schema-immutable (permissions: r-x), so active agent_worker
	// sessions minted on a write:* account (e.g. ACC-SYSTEM) must be retired to completed
	// rather than mutating account_id in place. Subsequent sessions bind to provisioned
	// ACC-AGENT-* accounts via .zqk/state/agent_seats.json.
	for _, sess := range res.Objects {
		if !isActiveAgentSession(sess) {
			continue
		}
		accID := objects.GetString(sess, objects.FieldKeyAccountID)
		if accountHasWriteStar(ctx, accID, sp) == emptyValue {
			continue
		}
		sessID := objects.GetString(sess, objects.FieldKeyID)
		if sessID == emptyValue {
			continue
		}
		updates := map[string]any{
			objects.FieldKeyStatus: zqksession.StatusCompleted,
		}
		if uerr := sp.Update(ctx, secCtx, sessID, updates); uerr != nil {
			continue
		}
	}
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
	resolvedSeats := resolveOnboardSeatNames(ctx, projectRoot, sp, seatNames)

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

	// 4. Retire any active agent_worker zqk_session seated on a write:* account.
	reconcileActiveAgentSessions(createCtx, secCtx, sp)

	if logger != nil && (len(createdAccounts) > 0 || len(createdRoles) > 0) {
		logging.Fluent(logger).Info("Provisioned per-seat non-admin agent accounts").
			Int("accounts_created", len(createdAccounts)).
			Int("roles_created", len(createdRoles)).
			Log()
	}

	return createdAccounts, createdRoles, nil
}

// EnsureAgentSeatAccountKeepingExisting provisions the scoped account for one seat
// and returns its account ID. EnsurePerSeatAgentAccounts rewrites agent_seats.json
// with exactly the seats it is given, so every recorded seat is re-converged too.
func EnsureAgentSeatAccountKeepingExisting(
	ctx context.Context,
	projectRoot string,
	sp storage.ObjectStorageProvider,
	seat string,
	logger logging.Logger,
) (string, error) {
	slug := sanitizeSeatSlug(seat)
	if slug == emptyValue {
		return "", fmt.Errorf("agent seat %q is empty after normalization", seat)
	}
	var names []string
	existing, err := loadAgentSeatsState(projectRoot)
	switch {
	case err == nil:
		for _, binding := range existing.Seats {
			names = append(names, binding.SeatName)
		}
	case !fileutil.IsNotExist(err):
		return "", fmt.Errorf("read agent seats state: %w", err)
	}
	names = append(names, slug)
	if _, _, err := EnsurePerSeatAgentAccounts(ctx, projectRoot, sp, names, logger); err != nil {
		return "", err
	}
	return seatAccountIDForSlug(slug), nil
}
