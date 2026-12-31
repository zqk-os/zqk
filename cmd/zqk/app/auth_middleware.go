package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// AuthMiddleware intercepts commands to enforce Identity/Role RBAC checks.
func AuthMiddleware(cmd *cobra.Command, projectRoot string) error {
	return authMiddleware(cmd, projectRoot, testing.Testing())
}

func isCodegenCommand(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	switch cmd.Name() {
	case "generate-command-builders",
		"generate-instance-builders",
		"generate-config-builders",
		"generate-api-builders",
		"generate-profile-builders",
		"generate-lifecycle-builders",
		"generate-trait-builders",
		"generate-routing-builders",
		"generate-spec-index",
		"generate-field-keys",
		"generate-pipeline-outcome-keys",
		"sync-id-prefixes-from-specs",
		"sync-glossary-from-specs":
		return cmd.Parent() == nil || cmd.Parent().Name() == "system"
	default:
		return false
	}
}

func shouldBypassAuthForTest(cmd *cobra.Command, inTesting bool) bool {
	if inTesting {
		bypassVal := zqkenv.TestBypassAuth().Get()
		if bypassVal == "1" {
			return true
		}
		if bypassVal != "0" {
			return true
		}
	}
	if (zqkenv.DevCodegen().Get() == "1" || zqkenv.Codegen().Get() == "1") && isCodegenCommand(cmd) {
		return true
	}
	return false
}

func authMiddleware(cmd *cobra.Command, projectRoot string, inTesting bool) error {
	// Builtins that may lack annotations. Everything else walks AnnRequiresSession
	// (including ancestors) — no command-name allowlists.
	switch cmd.Name() {
	case "help", "version", "completion", "quickstart", "start-here":
		return nil
	}
	if cli.SessionOptional(cmd) {
		return nil
	}

	ctx := concurrency.ContextOrBackground(cmd.Context())

	if shouldBypassAuthForTest(cmd, inTesting) {
		secCtx := pkgctx.NewTestSecurityContext()
		cmd.SetContext(pkgctx.WithSecurityContext(ctx, secCtx))
		return nil
	}

	if err := ensureKernelInitializedForAuth(projectRoot); err != nil {
		return err
	}

	// Honor a verified SecurityContext explicitly bound by an in-process caller (e.g. MCP server).
	// Bare ambient contexts from NewSystemContext do not carry this marker and must still authenticate.
	if pkgctx.HasDelegatedSecurityContext(ctx) {
		if delegated := pkgctx.GetSecurityContext(ctx); delegated != nil && strings.TrimSpace(delegated.AccountID) != "" {
			return nil
		}
	}

	// Verify signed MCP delegation proof before falling back to host credentials.
	if delegatedSecCtx, handled, err := resolveMCPDelegatedSecurityContext(projectRoot); handled {
		if err != nil {
			return err
		}
		cmd.SetContext(pkgctx.WithSecurityContext(ctx, delegatedSecCtx))
		return nil
	}

	rawAuthInput := zqkenv.APIKey().Get()
	credPath := authcred.ResolveCredentialPath(projectRoot)
	fileToken, err := loadFileCredentialToken(rawAuthInput, credPath, projectRoot)
	if err != nil {
		return err
	}
	if rawAuthInput == "" && fileToken == "" {
		return errfmt.Errorf("unauthorized: missing token in ~/%s/credentials or %s", paths.ProjectDataDir, zqkenv.APIKey())
	}

	authPrincipalCandidate := rawAuthInput
	if authPrincipalCandidate == "" {
		authPrincipalCandidate = fileToken
	}

	resolvedAccountID, err := resolveAuthAccountID(ctx, cmd, projectRoot, authPrincipalCandidate, rawAuthInput, fileToken)
	if err != nil {
		return err
	}
	if rawAuthInput == "" && strings.TrimSpace(zqkenv.AgentID().Get()) != "" {
		if seatAccountID, ok := authcred.ResolveSeatAccountFromAgentEnv(projectRoot); ok {
			resolvedAccountID = seatAccountID
		}
	}

	secCtx, err := resolveSecurityContextWithForeignCredFallback(projectRoot, resolvedAccountID, rawAuthInput, credPath)
	if err != nil {
		return err
	}

	cmd.SetContext(pkgctx.WithSecurityContext(ctx, secCtx))
	authcred.WriteIdentityStatus(projectRoot, authcred.SnapshotFromSecurityContext(secCtx, nil))
	return nil
}

func ensureKernelInitializedForAuth(projectRoot string) error {
	exe := brand.ExecutableName()
	if projectRoot == "" {
		return errfmt.Errorf("kernel not initialized: run '%s system init' to initialize project kernel", exe)
	}
	if _, statErr := fileutil.Stat(paths.ProjectDataDirPath(projectRoot)); statErr != nil {
		return errfmt.Errorf("kernel not initialized: run '%s system init' to initialize project kernel", exe)
	}
	if specErr := authcred.RequireRBACSpecs(projectRoot); specErr != nil {
		if config.IsLiteProfileForRoot(projectRoot) {
			return errfmt.Errorf("%w: this command needs the full kernel, which 'init --lite' does not seed; run '%s' to expand this workspace (lite search commands such as '%s' keep working)",
				ErrLiteWorkspaceWithoutKernel, paths.CLIUsage("init --merge"), paths.CLIUsage("grep"))
		}
		if _, procErr := fileutil.Stat(filepath.Join(projectRoot, paths.ProcessDir)); procErr == nil {
			return errfmt.Errorf("kernel not initialized: run '%s system init' to initialize project kernel (failed to load account schema: %v; if CAS YAML files exist and .index/.hashes are missing, run '%s system reindex')", exe, specErr, exe)
		}
		return errfmt.Errorf("kernel not initialized: run '%s system init' to initialize project kernel (failed to load account schema: %v)", exe, specErr)
	}
	return nil
}

// ErrLiteWorkspaceWithoutKernel marks kernel commands rejected in a workspace created by 'init --lite'.
var ErrLiteWorkspaceWithoutKernel = errors.New("ZQK Lite workspace has no Knowledge Kernel")

func loadFileCredentialToken(rawAuthInput, credPath, projectRoot string) (string, error) {
	if rawAuthInput != "" {
		return "", nil
	}
	resolvedToken, _, credErr := authcred.ResolveFileCredential(credPath, projectRoot)
	if credErr != nil {
		if hint := authcred.RecoveryHintForCredentialError(credErr); hint != "" && !strings.Contains(credErr.Error(), "auth rebind") {
			return "", errfmt.Newf("%v (%s)", credErr, hint)
		}
		return "", credErr
	}
	return resolvedToken, nil
}

func resolveAuthAccountID(ctx context.Context, cmd *cobra.Command, projectRoot, authPrincipalCandidate, rawAuthInput, fileToken string) (string, error) {
	type accountResolve struct {
		id  string
		err error
	}
	result := when.Result[accountResolve]().
		When(func() bool { return authcred.LooksLikeSessionToken(authPrincipalCandidate) }).
		Then(func() accountResolve {
			acc, err := resolveSessionAccountID(ctx, cmd, projectRoot, authPrincipalCandidate)
			return accountResolve{id: acc, err: err}
		}).
		OrElseWhen(func() bool { return authcred.LooksLikeIssuedAPIKey(authPrincipalCandidate) }).
		Then(func() accountResolve {
			// POL-AGENT-API-KEY-001: opaque API keys resolve via keystore fingerprint.
			match, resolveErr := authcred.ResolveAPIKey(projectRoot, authPrincipalCandidate)
			if resolveErr != nil {
				return accountResolve{err: errfmt.Errorf("unauthorized: invalid API key (not an ACC-* id and no keystore match); see POL-AGENT-API-KEY-001")}
			}
			return accountResolve{id: match.AccountID}
		}).
		OrElseWhen(func() bool { return rawAuthInput == "" && strings.HasPrefix(fileToken, "ACC-") }).
		Then(func() accountResolve {
			// Verified file-backed credential envelope / home credentials.
			return accountResolve{id: fileToken}
		}).
		OrElse(func() accountResolve {
			return accountResolve{err: errfmt.Errorf("unauthorized: invalid API key — bare account ID %q cannot be used directly in %s; supply an issued API key or session token", authPrincipalCandidate, zqkenv.APIKey())}
		}).
		Run()
	return result.id, result.err
}

func resolveSecurityContextWithForeignCredFallback(projectRoot, resolvedAccountID, rawAuthInput, credPath string) (*pkgctx.SecurityContext, error) {
	secCtx, err := resolveSecurityContext(projectRoot, resolvedAccountID)
	if err == nil {
		return secCtx, nil
	}
	// Fallback to local system account ONLY if the credentials came from a global/home file
	// (~/<brand>/credentials) and that foreign account does not exist in this project,
	// but this project has its own ACC-SYSTEM (COMMUNITY_FIRST_RUN: Leftover ~/.zqk/credentials must not block an empty directory).
	if rawAuthInput != "" || credPath == paths.CredentialsPath(projectRoot) || !authcred.HasAccountInIndex(projectRoot, pkgctx.SystemAccountID) {
		return nil, err
	}
	sysCtx, sysErr := resolveSecurityContext(projectRoot, pkgctx.SystemAccountID)
	if sysErr != nil {
		return nil, err
	}
	// Self-heal: persist a signed local credentials envelope so future invocations hit authenticated project credentials directly.
	localCred := paths.CredentialsPath(projectRoot)
	if !fileutil.Exists(localCred) {
		// Auth still succeeds via ACC-SYSTEM; local envelope can be retried on the next invocation.
		logging.LogSwallowedError(authcred.WriteSignedCredential(localCred, projectRoot, pkgctx.SystemAccountID, 0))
	}
	return sysCtx, nil
}

// resolveSessionAccountID reads the stored session on every call. Session
// status and idle expiry can change without changing the persisted session
// state file, so a cached account would let a completed or idle-expired
// session continue to authenticate.
func resolveSessionAccountID(ctx context.Context, cmd *cobra.Command, projectRoot, token string) (string, error) {
	sessionID := token
	var explicitPersona string
	if idx := strings.Index(sessionID, "|"); idx != -1 {
		explicitPersona = sessionID[idx:]
		sessionID = sessionID[:idx]
	}
	accID, err := readSessionAccountID(ctx, cmd, projectRoot, sessionID)
	if err != nil {
		return "", err
	}
	return accID + explicitPersona, nil
}

// readSessionAccountID rejects unknown sessions and sessions that are revoked,
// completed, archived, or expired, using the same rules as
// authcred.VerifyPresentedCredential.
func readSessionAccountID(ctx context.Context, cmd *cobra.Command, projectRoot, sessionID string) (string, error) {
	sp, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil || sp == nil {
		return "", errfmt.Errorf("unauthorized: storage not available to validate session: %w", err)
	}
	systemSecCtx := pkgctx.NewSystemSecurityContext()
	sessionObj, readErr := sp.Read(ctx, systemSecCtx, sessionID)
	if readErr != nil {
		if errors.Is(readErr, storage.ErrObjectNotFound) {
			return "", errfmt.Errorf("unauthorized: session %s not found", sessionID)
		}
		return "", errfmt.Errorf("unauthorized: session %s not found: %w", sessionID, readErr)
	}
	accID, err := cli.ValidateStoredSessionObject(projectRoot, sessionObj)
	if err != nil {
		if strings.Contains(err.Error(), "has no account_id") {
			return "", errfmt.Errorf("unauthorized: session %s has no account_id", sessionID)
		}
		return "", err
	}
	return accID, nil
}

func resolveSecurityContext(projectRoot string, rawAccountID string) (*pkgctx.SecurityContext, error) {
	var explicitPersona string

	// Tripartite Identity parsing: Account|Role|Persona
	parts := strings.Split(rawAccountID, "|")
	accountID := parts[0]
	if len(parts) >= 3 {
		// explicitRole = parts[1] (not currently utilized for filtering, but reserved for future role-based strictness)
		explicitPersona = parts[2]
	} else if len(parts) == 2 {
		explicitPersona = parts[1]
	}

	if explicitPersona == "" {
		explicitPersona = zqkenv.Persona().Get()
	}

	if accountID == pkgctx.SystemAccountID || accountID == "agent-session-token" {
		secCtx := pkgctx.NewSystemSecurityContext()
		secCtx.PersonaID = explicitPersona
		return secCtx, nil
	}
	if accountID == pkgctx.TestHarnessAccountID || accountID == "ACC-TEST-HARNESS" {
		secCtx := pkgctx.NewTestSecurityContext()
		secCtx.PersonaID = explicitPersona
		return secCtx, nil
	}
	if accountID == authcred.DefaultSwarmWorkerAccount {
		secCtx := pkgctx.NewSecurityContext(authcred.DefaultSwarmWorkerAccount, []string{"swarm_worker"}, authcred.DefaultSwarmWorkerPermissions())
		secCtx.PersonaID = firstNonEmpty(explicitPersona, "PER-SWARM-WORKER")
		return secCtx, nil
	}

	if !strings.HasPrefix(accountID, "ACC-") {
		return nil, errfmt.Errorf("unauthorized: account id must use ACC-* form (got %q); see POL-AGENT-ACCOUNT-LOGIN-001", accountID)
	}

	acc, err := authcred.LookupBoundAccount(projectRoot, accountID)
	if err != nil {
		return nil, err
	}
	roles := acc.Roles
	boundPersona := firstNonEmpty(explicitPersona, acc.PersonaRef, acc.Persona, firstNonEmpty(acc.PersonaRefs...))

	// Role permissions + aliases come from role objects (SeatDirectory), not a code table.
	permissions := authcred.PermissionsForAssignedRoles(authcred.NewDiskSeatDirectory(projectRoot), roles)

	if len(roles) == 0 || (boundPersona == "" && !personaLessAgentSeatAllowed(roles, permissions, acc.Permissions)) {
		return nil, errfmt.Errorf("unauthorized: account %s is not RBAC-ready (need roles + persona_ref; CRI-ACCOUNT-RBAC-READY)", accountID)
	}

	activeVocabularySchemes := authcred.VocabularySchemesForPersona(projectRoot, boundPersona)

	return &pkgctx.SecurityContext{
		AccountID:               accountID,
		Roles:                   roles,
		Permissions:             permissions,
		NamespaceID:             "*",
		PersonaID:               boundPersona,
		ActiveVocabularySchemes: activeVocabularySchemes,
	}, nil
}

// resolveMCPDelegatedSecurityContext enforces signed MCP subprocess delegation proofs.
// If either ZQK_MCP_DELEGATION_TOKEN or ZQK_MCP_ACCOUNT_ID is set, authentication fails
// closed unless a valid, unexpired, project-bound delegation token verifies cleanly.
func resolveMCPDelegatedSecurityContext(projectRoot string) (*pkgctx.SecurityContext, bool, error) {
	delegationToken := strings.TrimSpace(zqkenv.MCPDelegationToken().Get())
	claimedAccount := strings.TrimSpace(zqkenv.MCPAccountID().Get())
	if delegationToken == "" && claimedAccount == "" {
		return nil, false, nil
	}
	if delegationToken == "" {
		return nil, true, errfmt.Errorf("unauthorized: %s requires a valid signed %s", zqkenv.MCPAccountID().Name(), zqkenv.MCPDelegationToken().Name())
	}
	tok, err := authcred.VerifyMCPDelegationToken(delegationToken, projectRoot)
	if err != nil {
		return nil, true, errfmt.Newf("unauthorized: invalid MCP delegation token").Wrap(err)
	}
	if claimedAccount != "" && claimedAccount != tok.AccountID {
		return nil, true, errfmt.Errorf("unauthorized: %s does not match signed delegation token account", zqkenv.MCPAccountID().Name())
	}
	delegatedRef := tok.AccountID
	if tok.PersonaID != "" {
		delegatedRef = tok.AccountID + "|" + tok.PersonaID
	}
	secCtx, err := resolveSecurityContext(projectRoot, delegatedRef)
	if err != nil {
		return nil, true, err
	}
	return secCtx, true, nil
}

// personaLessAgentSeatAllowed delegates to authcred.PersonaLessAgentSeatAllowed.
func personaLessAgentSeatAllowed(roles, rolePermissions, accountPermissions []string) bool {
	return authcred.PersonaLessAgentSeatAllowed(roles, rolePermissions, accountPermissions)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstString(vals []string) string {
	return firstNonEmpty(vals...)
}
