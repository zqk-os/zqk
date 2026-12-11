// Package app: auth command group (login, logout) for session lifecycle.
// Login creates or reuses a session and persists it (file + env hint). Logout ends the session and clears state.

package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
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
		AddExample("End session", "%s auth logout")

	authCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAppAuthCommandBuilder(), &cobra.Command{
		Use: "auth",
	})
	helpBuilder.ApplyToCommand(authCmd)
	authCmd.AddCommand(NewLoginCmd())
	authCmd.AddCommand(NewLogoutCmd())
	return authCmd
}

// NewLoginCmd returns the login command.
func NewLoginCmd() *cobra.Command {
	loginCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAppLoginCommandBuilder(), &cobra.Command{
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
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return errfmt.Errorf("project root not found (run from project dir or set %s)", zqkenv.ProjectRoot().Name())
	}
	sp, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil || sp == nil {
		return errfmt.Newf("storage not available").Wrap(err)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background() // Background: request-or-shutdown derived
	}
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
		WritePersistedSessionID(ctx, projectRoot, sessionID, accountID, sp)
	} else if zqkenv.AgentID().Get() != EmptyValue || zqkenv.Persona().Get() != EmptyValue || (pkgctx.GetSecurityContext(ctx) != nil && pkgctx.GetSecurityContext(ctx).PersonaID != EmptyValue) {
		TouchSession(ctx, projectRoot, sessionID, title, accountID, sp)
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
		_ = fileutil.MkdirAll(credDir, paths.DirPerm700)
		credPath := filepath.Join(credDir, paths.CredentialsFile)
		_ = authcred.WriteSignedCredential(credPath, "", sessionID, 0)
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
}

// NewLogoutCmd returns the logout command.
func NewLogoutCmd() *cobra.Command {
	logoutCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewAppLogoutCommandBuilder(), &cobra.Command{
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
	if err == nil && sp != nil {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background() // Background: request-or-shutdown derived
		}
		EndZqkSession(ctx, projectRoot, sessionID, zqkStatusDone, accountID, sp)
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
