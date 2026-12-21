package app

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	authRebindFlagDryRun          = "dry-run"
	authRebindFlagConfirm         = "confirm"
	authRebindFlagYes             = "yes"
	authRebindFlagAccount         = "account"
	authRebindFlagReissueKeystore = "reissue-keystore"
	authRebindFlagReason          = "reason"

	authRebindConfirmWord     = "rebind"
	authRebindDigestPrefixLen = 12
	authRebindAuditEventType  = "auth_credential_rebind"
	authRebindObjectRef       = "system:credentials"
	authRebindJournalTitle    = "Credential Rebind"

	rebindStateValidProjectID    = "valid_project_id"
	rebindStateLegacyValid       = "legacy_path_bound_valid"
	rebindStateLegacyMismatch    = "legacy_path_bound_mismatch"
	rebindStateProjectIDMismatch = "project_id_mismatch"
	rebindStateSigningKeyMissing = "signing_key_unavailable"
	rebindStateSignatureInvalid  = "signature_invalid"
	rebindStateUnsignedBareToken = "unsigned_bare_token"
	rebindStateMissing           = "missing"
	rebindStateOtherInvalid      = "other_invalid"

	rebindActionNoop        = "noop"
	rebindActionWouldRebind = "would_rebind"
	rebindActionRebound     = "rebound"

	rebindStatusAlreadyBound = "already_bound"
	rebindStatusDryRun       = "dry_run"
	rebindStatusSuccess      = "success"

	rebindKeystoreKeep    = "keep"
	rebindKeystoreCreate  = "create"
	rebindKeystoreReissue = "reissue"
)

// authRebindReport is the non-secret structured result emitted by `zqk auth rebind`.
// It intentionally excludes raw signing key bytes, signed envelope tokens, and MAC signatures.
type authRebindReport struct {
	Action            string   `json:"action" yaml:"action"`
	Status            string   `json:"status" yaml:"status"`
	Changed           bool     `json:"changed" yaml:"changed"`
	DryRun            bool     `json:"dry_run" yaml:"dry_run"`
	ProjectRoot       string   `json:"project_root" yaml:"project_root"`
	CredentialsPath   string   `json:"credentials_path" yaml:"credentials_path"`
	CurrentState      string   `json:"current_state" yaml:"current_state"`
	AccountID         string   `json:"account_id" yaml:"account_id"`
	OldProjectID      string   `json:"old_project_id,omitempty" yaml:"old_project_id,omitempty"`
	NewProjectID      string   `json:"new_project_id,omitempty" yaml:"new_project_id,omitempty"`
	OldRootHashPrefix string   `json:"old_root_hash_prefix,omitempty" yaml:"old_root_hash_prefix,omitempty"`
	NewRootHashPrefix string   `json:"new_root_hash_prefix,omitempty" yaml:"new_root_hash_prefix,omitempty"`
	KeystoreAction    string   `json:"keystore_action" yaml:"keystore_action"`
	AuditLogPath      string   `json:"audit_log_path,omitempty" yaml:"audit_log_path,omitempty"`
	AuditRecorded     bool     `json:"audit_recorded" yaml:"audit_recorded"`
	JournalRecorded   bool     `json:"journal_recorded" yaml:"journal_recorded"`
	Reason            string   `json:"reason,omitempty" yaml:"reason,omitempty"`
	NextSteps         []string `json:"next_steps,omitempty" yaml:"next_steps,omitempty"`
}

type authRebindAuditRecord struct {
	Timestamp         string `json:"timestamp"`
	EventType         string `json:"event_type"`
	ProjectRoot       string `json:"project_root"`
	PreviousState     string `json:"previous_state"`
	AccountID         string `json:"account_id"`
	OldProjectID      string `json:"old_project_id,omitempty"`
	NewProjectID      string `json:"new_project_id"`
	OldRootHashPrefix string `json:"old_root_hash_prefix,omitempty"`
	NewRootHashPrefix string `json:"new_root_hash_prefix,omitempty"`
	KeystoreAction    string `json:"keystore_action"`
	Reason            string `json:"reason,omitempty"`
}

type credentialInspection struct {
	state             string
	oldProjectID      string
	oldRootHashPrefix string
	existingAccountID string
}

// NewAuthRebindCmd returns the `zqk auth rebind` command for safe, audited credential recovery.
func NewAuthRebindCmd() *cobra.Command {
	rebindCmd := bldr_cli_cmd_v1.NewAuthRebindCommandBuilder()
	// AuthMiddleware must not block `auth rebind` when existing credentials fail verification.
	cli.RequireSession(rebindCmd, false)
	cli.RequireStorage(rebindCmd, false)
	cli.RequireSchedulerCheck(rebindCmd, false)
	cli.BindAsyncProgress(rebindCmd, runAuthRebind)
	return rebindCmd
}

type authRebindOptions struct {
	dryRun          bool
	confirmed       bool
	accountFlag     string
	reissueKeystore bool
	reason          string
}

func parseAuthRebindOptions(cmd *cobra.Command) (authRebindOptions, error) {
	dryRun, err := cmd.Flags().GetBool(authRebindFlagDryRun)
	if err != nil {
		return authRebindOptions{}, err
	}
	confirmFlag, err := cmd.Flags().GetBool(authRebindFlagConfirm)
	if err != nil {
		return authRebindOptions{}, err
	}
	yesFlag, err := cmd.Flags().GetBool(authRebindFlagYes)
	if err != nil {
		return authRebindOptions{}, err
	}
	accountFlag, err := cmd.Flags().GetString(authRebindFlagAccount)
	if err != nil {
		return authRebindOptions{}, err
	}
	reissueKeystore, err := cmd.Flags().GetBool(authRebindFlagReissueKeystore)
	if err != nil {
		return authRebindOptions{}, err
	}
	reason, err := cmd.Flags().GetString(authRebindFlagReason)
	if err != nil {
		return authRebindOptions{}, err
	}
	return authRebindOptions{
		dryRun:          dryRun,
		confirmed:       confirmFlag || yesFlag,
		accountFlag:     accountFlag,
		reissueKeystore: reissueKeystore,
		reason:          strings.TrimSpace(reason),
	}, nil
}

func resolveRebindProjectRoot() (string, error) {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return EmptyValue, errfmt.Errorf("project root not found (run from project dir or set %s)", zqkenv.ProjectRoot().Name())
	}
	if _, statErr := fileutil.Stat(paths.ProjectDataDirPath(projectRoot)); statErr != nil {
		return EmptyValue, errfmt.Errorf("kernel not initialized: run '%s' first", paths.CLIUsage("system", "init"))
	}
	if specErr := authcred.RequireRBACSpecs(projectRoot); specErr != nil {
		return EmptyValue, errfmt.Errorf("kernel not initialized: failed to load account schema: %v", specErr)
	}
	return projectRoot, nil
}

func runAuthRebind(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveRebindProjectRoot()
	if err != nil {
		return err
	}
	opts, err := parseAuthRebindOptions(cmd)
	if err != nil {
		return err
	}

	credPath := paths.CredentialsPath(projectRoot)
	insp := inspectProjectCredential(credPath, projectRoot)
	localProjectID := authcred.ReadProjectID(projectRoot)
	newRootHashPrefix := shortDigestPrefix(authcred.ProjectRootHash(projectRoot))

	accountID, err := resolveRebindAccountID(projectRoot, opts.accountFlag, insp.existingAccountID)
	if err != nil {
		return err
	}

	keystoreAction := resolveKeystoreAction(opts.reissueKeystore)
	baseReport := authRebindReport{
		DryRun:            opts.dryRun,
		ProjectRoot:       projectRoot,
		CredentialsPath:   credPath,
		CurrentState:      insp.state,
		AccountID:         accountID,
		OldProjectID:      insp.oldProjectID,
		OldRootHashPrefix: insp.oldRootHashPrefix,
		NewRootHashPrefix: newRootHashPrefix,
		KeystoreAction:    keystoreAction,
		Reason:            opts.reason,
	}

	// Idempotent no-op when credentials are already bound to this workspace's project ID,
	// signed by the active key, targeting the same account, and no keystore reissue was requested.
	if insp.state == rebindStateValidProjectID && keystoreAction == rebindKeystoreKeep && insp.existingAccountID == accountID {
		baseReport.Action = rebindActionNoop
		baseReport.Status = rebindStatusAlreadyBound
		baseReport.NewProjectID = localProjectID
		return writeAuthRebindReport(cmd, baseReport)
	}

	if opts.dryRun {
		return writeAuthRebindReport(cmd, buildDryRunRebindReport(baseReport, projectRoot, localProjectID, opts.reissueKeystore))
	}

	if !opts.confirmed {
		if err := requireInteractiveRebindConfirmation(cmd.InOrStdin(), cmd.ErrOrStderr(), projectRoot); err != nil {
			return err
		}
	}

	appliedReport, err := applyAuthRebind(cmd, baseReport, projectRoot, credPath, accountID, keystoreAction)
	if err != nil {
		return err
	}
	return writeAuthRebindReport(cmd, appliedReport)
}

func resolveKeystoreAction(reissueKeystore bool) string {
	if reissueKeystore {
		return rebindKeystoreReissue
	}
	if !authcred.HasCredentialSigningKey() {
		return rebindKeystoreCreate
	}
	return rebindKeystoreKeep
}

func buildDryRunRebindReport(report authRebindReport, projectRoot, localProjectID string, reissueKeystore bool) authRebindReport {
	previewProjectID := localProjectID
	if previewProjectID == EmptyValue {
		previewProjectID = "(will generate new zqkproj-* id)"
	}
	confirmCmd := paths.CLIUsage("auth", "rebind", "--confirm")
	if reissueKeystore {
		confirmCmd = paths.CLIUsage("auth", "rebind", "--reissue-keystore", "--confirm")
	}
	report.Action = rebindActionWouldRebind
	report.Status = rebindStatusDryRun
	report.DryRun = true
	report.NewProjectID = previewProjectID
	report.AuditLogPath = paths.AuthRebindAuditLogPath(projectRoot)
	report.NextSteps = []string{fmt.Sprintf("Run '%s' to apply this credential rebind.", confirmCmd)}
	return report
}

func applyAuthRebind(
	cmd *cobra.Command,
	report authRebindReport,
	projectRoot, credPath, accountID, keystoreAction string,
) (authRebindReport, error) {
	if keystoreAction == rebindKeystoreReissue {
		if _, err := authcred.RotateCredentialSigningKey(); err != nil {
			return authRebindReport{}, errfmt.Newf("reissue credential signing key").Wrap(err)
		}
	} else {
		if _, err := authcred.EnsureCredentialSigningKey(); err != nil {
			return authRebindReport{}, errfmt.Newf("ensure credential signing key").Wrap(err)
		}
	}

	newProjectID, err := authcred.EnsureProjectID(projectRoot)
	if err != nil {
		return authRebindReport{}, errfmt.Newf("ensure stable project_id").Wrap(err)
	}
	if err := authcred.WriteSignedCredential(credPath, projectRoot, accountID, 0); err != nil {
		return authRebindReport{}, errfmt.Newf("write rebound credential envelope").Wrap(err)
	}
	// Fail-closed self-verification immediately after writing.
	if _, verifyErr := authcred.VerifyCredentialEnvelope(authcred.ReadCredentialToken(credPath), projectRoot); verifyErr != nil {
		return authRebindReport{}, errfmt.Newf("post-rebind credential verification failed").Wrap(verifyErr)
	}

	auditRec := authRebindAuditRecord{
		Timestamp:         time.Now().UTC().Format(time.RFC3339),
		EventType:         authRebindAuditEventType,
		ProjectRoot:       projectRoot,
		PreviousState:     report.CurrentState,
		AccountID:         accountID,
		OldProjectID:      report.OldProjectID,
		NewProjectID:      newProjectID,
		OldRootHashPrefix: report.OldRootHashPrefix,
		NewRootHashPrefix: report.NewRootHashPrefix,
		KeystoreAction:    keystoreAction,
		Reason:            report.Reason,
	}
	auditPath, auditErr := appendAuthRebindAuditRecord(projectRoot, auditRec)
	if auditErr != nil {
		return authRebindReport{}, errfmt.Newf("record credential rebind audit entry").Wrap(auditErr)
	}

	report.Action = rebindActionRebound
	report.Status = rebindStatusSuccess
	report.Changed = true
	report.DryRun = false
	report.NewProjectID = newProjectID
	report.AuditLogPath = auditPath
	report.AuditRecorded = true
	report.JournalRecorded = recordAuthRebindChangeJournal(cmd, projectRoot, auditRec)
	return report, nil
}

func inspectProjectCredential(credPath, projectRoot string) credentialInspection {
	if !fileutil.IsRegularFile(credPath) {
		return credentialInspection{state: rebindStateMissing}
	}
	data, err := fileutil.ReadFile(credPath)
	if err != nil {
		return credentialInspection{state: rebindStateOtherInvalid}
	}
	raw := strings.TrimSpace(string(data))
	if raw == EmptyValue {
		return credentialInspection{state: rebindStateMissing}
	}
	if !authcred.IsSignedCredentialEnvelope(raw) {
		res := credentialInspection{state: rebindStateUnsignedBareToken}
		if strings.HasPrefix(raw, "ACC-") {
			res.existingAccountID = raw
		}
		return res
	}

	var res credentialInspection
	if meta, metaErr := authcred.InspectCredentialEnvelopeUnverified(raw); metaErr == nil {
		res.oldProjectID = meta.ProjectID
		res.oldRootHashPrefix = shortDigestPrefix(meta.ProjectRootHash)
		res.existingAccountID = meta.AccountID
	}

	env, verifyErr := authcred.VerifyCredentialEnvelope(raw, projectRoot)
	if verifyErr == nil {
		res.oldProjectID = env.ProjectID
		res.oldRootHashPrefix = shortDigestPrefix(env.ProjectRootHash)
		res.existingAccountID = env.AccountID
		if env.ProjectID != EmptyValue {
			res.state = rebindStateValidProjectID
		} else {
			res.state = rebindStateLegacyValid
		}
		return res
	}

	switch {
	case errors.Is(verifyErr, authcred.ErrProjectRootMismatch):
		res.state = rebindStateLegacyMismatch
	case errors.Is(verifyErr, authcred.ErrProjectIdentityMismatch):
		res.state = rebindStateProjectIDMismatch
	case errors.Is(verifyErr, authcred.ErrSigningKeyUnavailable):
		res.state = rebindStateSigningKeyMissing
	case errors.Is(verifyErr, authcred.ErrCredentialSignatureInvalid):
		res.state = rebindStateSignatureInvalid
	default:
		res.state = rebindStateOtherInvalid
	}
	return res
}

func resolveRebindAccountID(projectRoot, explicitAccount, existingAccount string) (string, error) {
	candidate := strings.TrimSpace(explicitAccount)
	if candidate == EmptyValue {
		candidate = strings.TrimSpace(existingAccount)
	}
	if candidate == EmptyValue {
		candidate = pkgctx.SystemAccountID
	}
	if !strings.HasPrefix(candidate, "ACC-") {
		return EmptyValue, errfmt.Errorf("invalid account_id %q: must use ACC-* form", candidate)
	}
	if authcred.IsPrototypeAccount(candidate) {
		return EmptyValue, errfmt.Errorf("refusing to rebind prototype account %q", candidate)
	}
	if candidate != pkgctx.SystemAccountID && !authcred.HasAccountInIndex(projectRoot, candidate) {
		return EmptyValue, errfmt.Errorf("account %q does not exist in this workspace's account index", candidate)
	}
	return candidate, nil
}

func requireInteractiveRebindConfirmation(in io.Reader, out io.Writer, projectRoot string) error {
	if !isInteractiveReader(in) {
		return errfmt.Errorf(
			"rebind requires explicit confirmation in non-interactive mode: preview with '%s' and apply with '%s'",
			paths.CLIUsage("auth", "rebind", "--dry-run"),
			paths.CLIUsage("auth", "rebind", "--confirm"),
		)
	}
	return promptRebindConfirmation(in, out, projectRoot)
}

func promptRebindConfirmation(in io.Reader, out io.Writer, projectRoot string) error {
	if out != nil {
		if _, writeErr := fmt.Fprintf(out, "Rebind credentials for %s? Type %q to confirm: ", projectRoot, authRebindConfirmWord); writeErr != nil {
			return errfmt.Newf("write rebind prompt").Wrap(writeErr)
		}
	}
	reader := bufio.NewReader(in)
	line, readErr := reader.ReadString('\n')
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return errfmt.Newf("read rebind confirmation").Wrap(readErr)
	}
	if strings.TrimSpace(line) != authRebindConfirmWord {
		return errfmt.Errorf("credential rebind cancelled (expected %q confirmation)", authRebindConfirmWord)
	}
	return nil
}

func isInteractiveReader(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok || f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

func appendAuthRebindAuditRecord(projectRoot string, rec authRebindAuditRecord) (string, error) {
	auditPath := paths.AuthRebindAuditLogPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(auditPath)); err != nil {
		return EmptyValue, err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return EmptyValue, err
	}
	line = append(line, '\n')
	f, err := os.OpenFile(auditPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return EmptyValue, err
	}
	if _, writeErr := f.Write(line); writeErr != nil {
		if closeErr := f.Close(); closeErr != nil {
			return EmptyValue, errors.Join(writeErr, closeErr)
		}
		return EmptyValue, writeErr
	}
	if closeErr := f.Close(); closeErr != nil {
		return EmptyValue, closeErr
	}
	return auditPath, nil
}

func recordAuthRebindChangeJournal(cmd *cobra.Command, projectRoot string, rec authRebindAuditRecord) bool {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProcessDir)); err != nil {
		return false
	}
	ctx := concurrency.ContextOrBackground(cmd.Context())
	sp, err := cli.GetObjectStorageForCommand(cmd, projectRoot)
	if err != nil || sp == nil {
		return false
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	diffSummary := fmt.Sprintf(
		"credential rebind (%s): project_id %s -> %s, root_hash %s -> %s, account=%s, keystore=%s",
		rec.PreviousState,
		nonEmptyOrNone(rec.OldProjectID),
		rec.NewProjectID,
		nonEmptyOrNone(rec.OldRootHashPrefix),
		nonEmptyOrNone(rec.NewRootHashPrefix),
		rec.AccountID,
		rec.KeystoreAction,
	)
	if rec.Reason != EmptyValue {
		diffSummary += " reason=" + rec.Reason
	}
	opts := &storage.ChangeJournalEntryOptions{
		ChangeType:   "update",
		ObjectRef:    authRebindObjectRef,
		DiffSummary:  diffSummary,
		ChangedPaths: []string{paths.CredentialsFile, paths.ProjectIDFile},
		Title:        authRebindJournalTitle,
		CreatedBy:    rec.AccountID,
		AccountID:    rec.AccountID,
		Roles:        append([]string(nil), secCtx.Roles...),
	}
	return storage.CreateChangeJournalEntryWithBuilder(ctx, projectRoot, secCtx, sp, opts) == nil
}

func writeAuthRebindReport(cmd *cobra.Command, report authRebindReport) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatJSONL || format == cli.FormatYAML {
		return cli.FormatOutput(cmd, report)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "action: %s\n", report.Action)
	fmt.Fprintf(&b, "status: %s\n", report.Status)
	fmt.Fprintf(&b, "changed: %t\n", report.Changed)
	fmt.Fprintf(&b, "current_state: %s\n", report.CurrentState)
	fmt.Fprintf(&b, "account_id: %s\n", report.AccountID)
	if report.OldProjectID != EmptyValue {
		fmt.Fprintf(&b, "old_project_id: %s\n", report.OldProjectID)
	}
	if report.NewProjectID != EmptyValue {
		fmt.Fprintf(&b, "new_project_id: %s\n", report.NewProjectID)
	}
	if report.OldRootHashPrefix != EmptyValue {
		fmt.Fprintf(&b, "old_root_hash_prefix: %s\n", report.OldRootHashPrefix)
	}
	if report.NewRootHashPrefix != EmptyValue {
		fmt.Fprintf(&b, "new_root_hash_prefix: %s\n", report.NewRootHashPrefix)
	}
	fmt.Fprintf(&b, "keystore_action: %s\n", report.KeystoreAction)
	if report.AuditLogPath != EmptyValue {
		fmt.Fprintf(&b, "audit_log_path: %s\n", report.AuditLogPath)
	}
	fmt.Fprintf(&b, "audit_recorded: %t\n", report.AuditRecorded)
	for _, step := range report.NextSteps {
		fmt.Fprintf(&b, "next_step: %s\n", step)
	}
	return cli.WriteOutput(cmd, []byte(b.String()))
}

func shortDigestPrefix(digest string) string {
	trimmed := strings.TrimSpace(digest)
	if len(trimmed) > authRebindDigestPrefixLen {
		return trimmed[:authRebindDigestPrefixLen]
	}
	return trimmed
}

func nonEmptyOrNone(v string) string {
	if strings.TrimSpace(v) == EmptyValue {
		return "(none)"
	}
	return strings.TrimSpace(v)
}
