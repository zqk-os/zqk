// Package app: auth command group (login, logout) for session lifecycle.
// Login creates or reuses a session and persists it (file + env hint). Logout ends the session and clears state.

package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
)

// NewAuthCmd returns the top-level auth command (login, logout).
func NewAuthCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Session and authentication",
		"Login and logout for CLI session lifecycle.",
		"",
		fmt.Sprintf("Session ID can be stored in %s (env) or in %s (file).", zqkenv.SessionID().Name(), paths.SessionStateRel()),
		"Multiple terminals share the same session via the file; a file lock ensures consistency.",
		"Use 'auth login' to create or reuse a session; use 'auth logout' to end it.",
	).
		AddExample("Create or reuse session", "%s auth login").
		AddExample("End session", "%s auth logout").
		AddExample("Rebind credentials after directory move or keystore recovery", "%s auth rebind --dry-run")

	authCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAuthCommandBuilder(), &cobra.Command{
		Use: "auth",
	})
	helpBuilder.ApplyToCommand(authCmd)
	authCmd.AddCommand(NewLoginCmd())
	authCmd.AddCommand(NewLogoutCmd())
	authCmd.AddCommand(NewAuthPersonaCmd())
	authCmd.AddCommand(NewAuthWhoamiCmd())
	authCmd.AddCommand(NewAuthRebindCmd())
	return authCmd
}

// NewLoginCmd returns the login command.
func NewLoginCmd() *cobra.Command {
	loginCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAuthLoginCommandBuilder(), &cobra.Command{
		Use:   "login",
		Short: "Create or reuse a CLI session (persisted for multiple terminals)",
		Long: fmt.Sprintf(
			"Creates a new session or reuses the current one if still active.\n"+
				"The active session ID is stored in %s (under lock) and materialized as a zqk_session object in kernel storage.\n"+
				"List active sessions with: %s\n"+
				"Optionally set %s in your shell to pin the session to this process tree. Set %s / %s to bind agent and persona identity on the session object.",
			paths.SessionStateRel(),
			paths.CLIUsage("object", "list", "zqk_session"),
			zqkenv.SessionID().Name(),
			zqkenv.AgentID().Name(),
			zqkenv.Persona().Name(),
		),
	})
	cli.RequireSession(loginCmd, false) // login owns create/reuse; root must not start session
	cli.BindAsyncProgress(loginCmd, runLogin)
	cli.AddCommonFlags(loginCmd)
	return loginCmd
}

func runLogin(cmd *cobra.Command, _ []string) error {
	return withAuthCommandStorage(cmd, func(projectRoot string, sp storage.ObjectStorageProvider) error {
		ctx := concurrency.ContextOrBackground(cmd.Context())
		title := cmd.CommandPath()
		accountID := pkgctx.SystemAccountID
		if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil && secCtx.AccountID != "" {
			accountID = secCtx.AccountID
		}
		sessionID, reused := TryReuseSession(ctx, projectRoot, title, accountID, sp)
		if !reused {
			sessionID = StartZqkSession(ctx, projectRoot, title, accountID, sp)
			if sessionID == EmptyValue {
				return errfmt.Errorf("failed to create session")
			}
			if !zqksession.IsAgentProcess(ctx) {
				WritePersistedSessionID(ctx, projectRoot, sessionID, accountID, sp)
			}
		} else if zqkenv.AgentID().Get() != EmptyValue || zqkenv.Persona().Get() != EmptyValue || (pkgctx.GetSecurityContext(ctx) != nil && pkgctx.GetSecurityContext(ctx).PersonaID != EmptyValue) {
			if touchErr := TouchSession(ctx, projectRoot, sessionID, title, accountID, sp); touchErr != nil {
				return errfmt.Errorf("login could not refresh session identity: %w", touchErr)
			}
		}
		profile := profileHuman
		if c := cli.GetContext(cmd); c != nil {
			profile = c.Profile
		}
		logger := logging.GetLoggerFromProfile(profile)
		if reused {
			logging.Fluent(logger).Info("Using existing session").
				String("session_id", sessionID).
				Log()
		} else {
			logging.Fluent(logger).Info("Session created").
				String("session_id", sessionID).
				Log()
		}

		// Persist a signed credential envelope to ~/<brand-data-dir>/credentials
		hadSigningKey := authcred.HasCredentialSigningKey()
		home, err := fileutil.UserHomeDir()
		if err == nil {
			credDir := filepath.Join(home, paths.ProjectDataDir)
			if mkdirErr := fileutil.MkdirAll(credDir, paths.DirPerm700); mkdirErr != nil {
				logging.Fluent(logger).Debug("Could not create home credentials directory").
					String("path", credDir).
					WithError(mkdirErr).
					Log()
			} else {
				credPath := filepath.Join(credDir, paths.CredentialsFile)
				if writeErr := authcred.WriteSignedCredential(credPath, "", sessionID, 0); writeErr != nil {
					logging.Fluent(logger).Debug("Could not persist home credentials envelope").
						String("path", credPath).
						WithError(writeErr).
						Log()
				}
			}
		}

		// Upgrade an existing unsigned/invalid project-local credentials file (e.g. pre-v0.11.12 bare
		// ACC-* token) so initializing the out-of-tree signing key does not brick this workspace (#2699).
		localCredPath := paths.CredentialsPath(projectRoot)
		if fileutil.IsRegularFile(localCredPath) && authcred.NeedsSignedCredentialUpgrade(localCredPath, projectRoot) {
			if writeErr := authcred.WriteSignedCredential(localCredPath, projectRoot, accountID, 0); writeErr == nil {
				logging.Fluent(logger).Info("Upgraded project credentials file to signed envelope").
					String("path", localCredPath).
					Log()
			}
		}
		if !hadSigningKey && authcred.HasCredentialSigningKey() {
			logging.Fluent(logger).Info(
				fmt.Sprintf("Initialized out-of-tree credential signing key; upgrade any other pre-v0.11.12 workspaces via '%s' or '%s'",
					paths.CLIUsage("auth login"),
					paths.CLIUsage("system init --force"),
				),
			).Log()
		}

		// Hint for tying session to this shell (env is process-specific; file is shared across terminals)
		logging.Fluent(logger).Info("To use this session in this shell only, run: export " + zqkenv.SessionID().Name() + "=" + sessionID).Log()
		return cli.WriteOutput(cmd, []byte("session_id: "+sessionID+"\n"))
	})
}

// NewLogoutCmd returns the logout command.
func NewLogoutCmd() *cobra.Command {
	logoutCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAuthLogoutCommandBuilder(), &cobra.Command{
		Use:   "logout",
		Short: "End the current CLI session and clear persisted state",
		Long:  fmt.Sprintf("Ends the current session (status set to completed), removes %s, and optionally unset %s in your shell.", paths.SessionStateRel(), zqkenv.SessionID().Name()),
	})
	cli.RequireSession(logoutCmd, false) // logout ends session; root must not start/reuse
	cli.BindAsyncProgress(logoutCmd, runLogout)
	cli.AddCommonFlags(logoutCmd)
	return logoutCmd
}

func runLogout(cmd *cobra.Command, _ []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return errfmt.Errorf("project root not found")
	}
	sessionID := GetCurrentSessionID(projectRoot)
	if sessionID == EmptyValue {
		profile := profileHuman
		if c := cli.GetContext(cmd); c != nil {
			profile = c.Profile
		}
		logging.Fluent(logging.GetLoggerFromProfile(profile)).Info("No current session").Log()
		return nil
	}
	accountID := pkgctx.SystemAccountID
	if secCtx := pkgctx.GetSecurityContext(cmd.Context()); secCtx != nil && secCtx.AccountID != "" {
		accountID = secCtx.AccountID
	}
	sp, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil {
		return errfmt.Errorf("logout could not end session: storage not available: %w", err)
	}
	if sp == nil {
		return errfmt.Errorf("logout could not end session: storage not available")
	}
	ctx := concurrency.ContextOrBackground(cmd.Context())
	if endErr := EndZqkSession(ctx, projectRoot, sessionID, zqkStatusDone, accountID, sp); endErr != nil {
		// Keep the persisted session so logout can be retried, and do not
		// report the session as ended when the stored status did not change.
		return errfmt.Errorf("logout could not end session: %w", endErr)
	}
	ClearPersistedSession(projectRoot)
	profile := profileHuman
	if c := cli.GetContext(cmd); c != nil {
		profile = c.Profile
	}
	logging.Fluent(logging.GetLoggerFromProfile(profile)).Info("Session ended").
		String("session_id", sessionID).
		Log()
	logging.Fluent(logging.GetLoggerFromProfile(profile)).Info(
		"To clear from your shell, run: unset " + zqkenv.SessionID().Name(),
	).Log()
	return nil
}

// NewAuthPersonaCmd returns the `auth persona <PER-id>` command.
func NewAuthPersonaCmd() *cobra.Command {
	personaCmd := bldr_cli_cmd_v1.NewAuthPersonaCommandBuilder()
	personaCmd.Use = "persona <PER-id>"
	cli.BindAsyncProgress(personaCmd, runAuthPersona)
	return personaCmd
}

func runAuthPersona(cmd *cobra.Command, args []string) error {
	newPersonaID := strings.TrimSpace(args[0])
	if newPersonaID == EmptyValue {
		return errfmt.Errorf("persona ID is required (e.g. PER-DEFAULT-DEV)")
	}
	return withAuthCommandStorage(cmd, func(projectRoot string, sp storage.ObjectStorageProvider) error {
		ctx := concurrency.ContextOrBackground(cmd.Context())
		secCtx := pkgctx.GetSecurityContext(ctx)
		if secCtx == nil {
			secCtx = pkgctx.NewSystemSecurityContext()
		}

		sessionID := GetZqkSessionIDFromContext(ctx)
		if sessionID == EmptyValue {
			sessionID = GetCurrentSessionID(projectRoot)
		}
		if sessionID == EmptyValue {
			return errfmt.Errorf("no active zqk_session found; establish a session first via '%s'", paths.CLIUsage("auth login"))
		}

		personaObj, personaErr := sp.Read(ctx, secCtx, newPersonaID)
		if personaErr != nil || personaObj == nil {
			return errfmt.Errorf("persona %q not found", newPersonaID)
		}
		if kind := objects.GetString(personaObj, objects.FieldKeyKind); kind != objects.KindPersona {
			return errfmt.Errorf("object %q is %q, expected %q", newPersonaID, kind, objects.KindPersona)
		}

		oldPersona, sessionObj, err := zqksession.UpdatePersona(ctx, projectRoot, sessionID, newPersonaID, secCtx.AccountID, sp)
		if err != nil {
			return err
		}

		// Hydrate full identity from the updated session while preserving account and session unchanged.
		accountID := objects.GetString(sessionObj, objects.FieldKeyAccountID)
		if accountID == EmptyValue {
			accountID = pkgctx.ActorIDForAttribution(secCtx.AccountID)
		}
		hostSessionID := objects.GetString(sessionObj, objects.FieldKeyHostSessionID)
		if hostSessionID == EmptyValue {
			hostSessionID = zqkenv.ResolveHostSessionID()
		}
		parentSessionID := objects.GetString(sessionObj, objects.FieldKeyParentSessionRef)
		if parentSessionID == EmptyValue {
			parentSessionID = strings.TrimSpace(zqkenv.ParentSessionID().Get())
		}
		agentID := objects.GetString(sessionObj, objects.FieldKeyAgentID)
		if agentID == EmptyValue {
			agentID = strings.TrimSpace(zqkenv.AgentID().Get())
		}

		diffSummary := fmt.Sprintf("persona changed: %s -> %s", oldPersona, newPersonaID)
		if oldPersona == EmptyValue {
			diffSummary = fmt.Sprintf("persona changed: (none) -> %s", newPersonaID)
		}

		// Append immutable persona change journal entry (earlier entries are never rewritten).
		journalOpts := &storage.ChangeJournalEntryOptions{
			ChangeType:      "update",
			ObjectRef:       objects.KindZqkSession + ":" + sessionID,
			DiffSummary:     diffSummary,
			ChangedPaths:    []string{objects.FieldKeyPersonaRef},
			Title:           fmt.Sprintf("Persona Change: %s (%s)", sessionID, newPersonaID),
			CreatedBy:       accountID,
			AccountID:       accountID,
			Roles:           append([]string(nil), secCtx.Roles...),
			PersonaID:       newPersonaID,
			AgentID:         agentID,
			SessionID:       sessionID,
			HostSessionID:   hostSessionID,
			ParentSessionID: parentSessionID,
			OldPersonaID:    oldPersona,
			NewPersonaID:    newPersonaID,
		}
		if err := storage.CreateChangeJournalEntryWithBuilder(ctx, projectRoot, secCtx, sp, journalOpts); err != nil {
			return errfmt.Newf("record persona change journal entry").Wrap(err)
		}

		result := map[string]any{
			"session_id":        sessionID,
			"account_id":        accountID,
			"old_persona_id":    oldPersona,
			"new_persona_id":    newPersonaID,
			"host_session_id":   hostSessionID,
			"parent_session_id": parentSessionID,
		}
		format := cli.GetFormat(cmd)
		if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
			return cli.FormatOutput(cmd, result)
		}
		return cli.WriteOutput(cmd, []byte(fmt.Sprintf("session_id: %s\naccount_id: %s\nold_persona_id: %s\nnew_persona_id: %s\n", sessionID, accountID, oldPersona, newPersonaID)))
	})
}

// NewAuthWhoamiCmd returns the `auth whoami` command.
func NewAuthWhoamiCmd() *cobra.Command {
	whoamiCmd := bldr_cli_cmd_v1.NewAuthWhoamiCommandBuilder()
	cli.BindAsyncProgress(whoamiCmd, runAuthWhoami)
	return whoamiCmd
}

func runAuthWhoami(cmd *cobra.Command, _ []string) error {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return errfmt.Errorf("project root not found (run from project dir or set %s)", zqkenv.ProjectRoot().Name())
	}
	if err := authcred.VerifyPresentedCredential(projectRoot); err != nil {
		return err
	}
	ctx := concurrency.ContextOrBackground(cmd.Context())
	// Prefer the same effective write-path account as attest/pre-edit (#2813/#2881).
	// Do not silently fall back to ACC-SYSTEM when a seat key resolves but the
	// account is not yet RBAC-ready (missing persona_ref from agent-onboard).
	secCtx := resolveWhoamiSecurityContext(projectRoot, ctx)
	sp, spErr := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if spErr != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Debug("whoami storage lookup unavailable").
			WithError(spErr).
			Log()
		sp = nil
	}
	sessionID := GetZqkSessionIDFromContext(ctx)
	if sessionID == EmptyValue {
		sessionID = GetCurrentSessionID(projectRoot)
	}

	record := zqksession.ResolveWhoamiRecord(ctx, projectRoot, sessionID, secCtx, sp)
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, record)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "account_id: %s\n", record.AccountID)
	if len(record.Roles) > 0 {
		fmt.Fprintf(&b, "roles: %s\n", strings.Join(record.Roles, ", "))
	}
	if record.PersonaID != EmptyValue {
		fmt.Fprintf(&b, "persona_id: %s\n", record.PersonaID)
	}
	if record.AgentID != EmptyValue {
		fmt.Fprintf(&b, "agent_id: %s\n", record.AgentID)
	}
	if record.SessionID != EmptyValue {
		fmt.Fprintf(&b, "session_id: %s\n", record.SessionID)
	}
	if record.HostSessionID != EmptyValue {
		fmt.Fprintf(&b, "host_session_id: %s\n", record.HostSessionID)
	}
	if record.ParentSessionID != EmptyValue {
		fmt.Fprintf(&b, "parent_session_id: %s\n", record.ParentSessionID)
	}
	fmt.Fprintf(&b, "is_agent_session: %t\n", record.IsAgentSession)
	if record.GitAuthorName != EmptyValue || record.GitAuthorEmail != EmptyValue {
		fmt.Fprintf(&b, "git_identity: %s <%s>\n", record.GitAuthorName, record.GitAuthorEmail)
	}
	if record.GitCarrier != EmptyValue {
		fmt.Fprintf(&b, "git_carrier: %s\n", record.GitCarrier)
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}

// resolveWhoamiSecurityContext resolves the effective write-path identity for
// `auth whoami`, matching `attest record` and the pre-edit hook (#2881).
func resolveWhoamiSecurityContext(projectRoot string, ctx context.Context) *pkgctx.SecurityContext {
	if envAcct, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); ok {
		if resolved, err := resolveSecurityContext(projectRoot, envAcct); err == nil && resolved != nil {
			return resolved
		}
		return securityContextForWhoamiAccount(projectRoot, envAcct)
	}
	if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil {
		return secCtx
	}
	// Attest/hook fall back to ACC-GUEST when no env identity is present.
	return pkgctx.NewGuestSecurityContext()
}

// securityContextForWhoamiAccount builds a display SecurityContext from a bound
// account even when persona_ref is missing (agent-onboard seats are roles-only).
func securityContextForWhoamiAccount(projectRoot, accountID string) *pkgctx.SecurityContext {
	accountID = strings.TrimSpace(accountID)
	if accountID == EmptyValue {
		return pkgctx.NewGuestSecurityContext()
	}
	if accountID == pkgctx.SystemAccountID {
		sec := pkgctx.NewSystemSecurityContext()
		sec.PersonaID = strings.TrimSpace(zqkenv.Persona().Get())
		return sec
	}
	acc, err := authcred.LookupBoundAccount(projectRoot, accountID)
	if err != nil {
		return pkgctx.NewSecurityContext(accountID, nil, nil)
	}
	perms := authcred.PermissionsForAssignedRoles(authcred.NewDiskSeatDirectory(projectRoot), acc.Roles)
	persona := firstNonEmpty(acc.PersonaRef, acc.Persona, firstString(acc.PersonaRefs), zqkenv.Persona().Get())
	return &pkgctx.SecurityContext{
		AccountID:   accountID,
		Roles:       acc.Roles,
		Permissions: perms,
		NamespaceID: "*",
		PersonaID:   persona,
	}
}

// openAuthCommandStorage resolves the project root and object storage used by auth commands.
func openAuthCommandStorage(cmd *cobra.Command) (string, storage.ObjectStorageProvider, error) {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return "", nil, errfmt.Errorf("project root not found (run from project dir or set %s)", zqkenv.ProjectRoot().Name())
	}
	sp, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil || sp == nil {
		return "", nil, errfmt.Newf("storage not available").Wrap(err)
	}
	return projectRoot, sp, nil
}

func withAuthCommandStorage(cmd *cobra.Command, fn func(projectRoot string, sp storage.ObjectStorageProvider) error) error {
	projectRoot, sp, err := openAuthCommandStorage(cmd)
	if err != nil {
		return err
	}
	return fn(projectRoot, sp)
}
