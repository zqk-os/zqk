package agent

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

const (
	certFlagSession = "session"
	certFlagAccount = "account"
	certFlagSeat    = "seat"
	certFlagRoles   = "roles"
	certFlagTTL     = "ttl"
	certFlagProject = "project"
	certFlagOutDir  = "out-dir"
	certFlagSerial  = "serial"
	certFlagReason  = "reason"
	certFlagFormat  = "format"

	certFormatText  = "text"
	certFormatTable = "table"
	certFormatJSON  = "json"
	certFormatYAML  = "yaml"

	certFileName    = "cert.pem"
	keyFileName     = "key.pem"
	revokedFileName = "revoked.json"
)

type certSecretStoreOpener func(ctx context.Context) (secretstore.Store, error)

func defaultCertSecretStoreOpener(_ context.Context) (secretstore.Store, error) {
	return secretstore.ResolveBackend(secretstore.BackendConfig{})
}

type certIssuePayload struct {
	ProjectID string   `json:"project_id" yaml:"project_id"`
	AccountID string   `json:"account_id" yaml:"account_id"`
	SeatID    string   `json:"seat_id" yaml:"seat_id"`
	SessionID string   `json:"session_id" yaml:"session_id"`
	Roles     []string `json:"roles,omitempty" yaml:"roles,omitempty"`
	Serial    string   `json:"serial" yaml:"serial"`
	CertPath  string   `json:"cert_path" yaml:"cert_path"`
	KeyPath   string   `json:"key_path" yaml:"key_path"`
	NotBefore string   `json:"not_before" yaml:"not_before"`
	NotAfter  string   `json:"not_after" yaml:"not_after"`
}

type certInspectPayload struct {
	CertPath    string   `json:"cert_path" yaml:"cert_path"`
	ProjectID   string   `json:"project_id" yaml:"project_id"`
	AccountID   string   `json:"account_id" yaml:"account_id"`
	SeatID      string   `json:"seat_id" yaml:"seat_id"`
	SessionID   string   `json:"session_id" yaml:"session_id"`
	Roles       []string `json:"roles,omitempty" yaml:"roles,omitempty"`
	Serial      string   `json:"serial" yaml:"serial"`
	Subject     string   `json:"subject" yaml:"subject"`
	Issuer      string   `json:"issuer" yaml:"issuer"`
	Fingerprint string   `json:"fingerprint_sha256" yaml:"fingerprint_sha256"`
	NotBefore   string   `json:"not_before" yaml:"not_before"`
	NotAfter    string   `json:"not_after" yaml:"not_after"`
	Expired     bool     `json:"expired" yaml:"expired"`
	CAVerified  bool     `json:"ca_verified" yaml:"ca_verified"`
}

type revocationEntry struct {
	SessionID string `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	Serial    string `json:"serial,omitempty" yaml:"serial,omitempty"`
	Reason    string `json:"reason,omitempty" yaml:"reason,omitempty"`
	RevokedAt string `json:"revoked_at" yaml:"revoked_at"`
}

type revocationList struct {
	Entries []revocationEntry `json:"entries" yaml:"entries"`
}

type certRevokePayload struct {
	SessionID      string `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	Serial         string `json:"serial,omitempty" yaml:"serial,omitempty"`
	Reason         string `json:"reason" yaml:"reason"`
	RevokedAt      string `json:"revoked_at" yaml:"revoked_at"`
	RevokedPath    string `json:"revoked_path" yaml:"revoked_path"`
	SessionUpdated bool   `json:"session_updated" yaml:"session_updated"`
}

// NewCertCmd creates the `zqk agent cert` command group.
func NewCertCmd() *cobra.Command {
	return newCertCmdWithStore(defaultCertSecretStoreOpener)
}

func newCertCmdWithStore(openStore certSecretStoreOpener) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCertCommandBuilder()
	cmd.AddCommand(newCertIssueCmdWithStore(openStore))
	cmd.AddCommand(NewCertInspectCmd())
	cmd.AddCommand(NewCertRevokeCmd())
	return cmd
}

// NewCertIssueCmd creates the `zqk agent cert issue` subcommand.
func NewCertIssueCmd() *cobra.Command {
	return newCertIssueCmdWithStore(defaultCertSecretStoreOpener)
}

func newCertIssueCmdWithStore(openStore certSecretStoreOpener) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCertIssueCommandBuilder()
	cmd.RunE = cli.WithProcessor(func(c *cobra.Command, _ []string, proc *cli.Processor) error {
		return runCertIssue(c, proc, openStore)
	})
	return cmd
}

// NewCertInspectCmd creates the `zqk agent cert inspect` subcommand.
func NewCertInspectCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCertInspectCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCertInspect)
	return cmd
}

// NewCertRevokeCmd creates the `zqk agent cert revoke` subcommand.
func NewCertRevokeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentCertRevokeCommandBuilder()
	cmd.RunE = cli.WithProcessor(runCertRevoke)
	return cmd
}

func resolveCertProjectAndFormat(cmd *cobra.Command, proc *cli.Processor) (projectRoot, sessionID, format string, flags clipkg.FlagBag, err error) {
	if proc == nil || strings.TrimSpace(proc.ProjectRoot()) == "" {
		return "", "", "", flags, errfmt.Errorf("project root is required")
	}
	sessionID = strings.TrimSpace(flags.String(cmd, certFlagSession))
	format, err = normalizeCertFormat(flags.String(cmd, certFlagFormat))
	if err != nil {
		return "", "", "", flags, err
	}
	return proc.ProjectRoot(), sessionID, format, flags, nil
}

type certIssueParams struct {
	accountID string
	seatID    string
	roles     []string
	ttl       time.Duration
	projectID string
	outDir    string
}

func resolveCertIssueParams(proc *cli.Processor, projectRoot, sessionID string, cmd *cobra.Command, flags clipkg.FlagBag) (context.Context, certIssueParams, error) {
	ctx, sec, sp := procStorageTuple(proc)
	accountID := strings.TrimSpace(flags.String(cmd, certFlagAccount))
	seatID := strings.TrimSpace(flags.String(cmd, certFlagSeat))
	if seatID == "" {
		seatID = "default"
	}
	ttl := pki.DefaultAgentCertTTL
	if ttlStr := strings.TrimSpace(flags.String(cmd, certFlagTTL)); ttlStr != "" {
		parsedTTL, parseErr := time.ParseDuration(ttlStr)
		if parseErr != nil {
			return ctx, certIssueParams{}, errfmt.Errorf("invalid --ttl %q: %w", ttlStr, parseErr)
		}
		ttl = parsedTTL
	}

	revoked, revErr := isSessionRevokedInList(projectRoot, sessionID)
	if revErr != nil {
		return ctx, certIssueParams{}, revErr
	}
	if revoked {
		return ctx, certIssueParams{}, errfmt.Errorf("session %q has been revoked", sessionID)
	}

	if sp != nil {
		sessionObj, readErr := sp.Read(ctx, sec, sessionID)
		if readErr == nil && sessionObj != nil {
			if err := validateActiveSessionObj(sessionID, sessionObj); err != nil {
				return ctx, certIssueParams{}, err
			}
			if accountID == "" {
				if acc, ok := sessionObj[objects.FieldKeyAccountID].(string); ok {
					accountID = strings.TrimSpace(acc)
				}
			}
		} else if readErr != nil && !errors.Is(readErr, storage.ErrObjectNotFound) && accountID == "" {
			return ctx, certIssueParams{}, errfmt.Errorf("read session %q: %w", sessionID, readErr)
		}
	}
	if accountID == "" {
		return ctx, certIssueParams{}, errfmt.Errorf("account ID is required (--account)")
	}

	projectID := strings.TrimSpace(flags.String(cmd, certFlagProject))
	if projectID == "" {
		var err error
		projectID, err = authcred.EnsureProjectID(projectRoot)
		if err != nil {
			return ctx, certIssueParams{}, errfmt.Errorf("resolve project ID: %w", err)
		}
	}
	outDir := strings.TrimSpace(flags.String(cmd, certFlagOutDir))
	if outDir == "" {
		outDir = filepath.Join(projectRoot, paths.ProjectDataDir, "pki", "certs", sessionID)
	}
	return ctx, certIssueParams{
		accountID: accountID,
		seatID:    seatID,
		roles:     flags.StringSliceTrimmed(cmd, certFlagRoles),
		ttl:       ttl,
		projectID: projectID,
		outDir:    outDir,
	}, nil
}

func runCertIssue(cmd *cobra.Command, proc *cli.Processor, openStore certSecretStoreOpener) error {
	projectRoot, sessionID, format, flags, err := resolveCertProjectAndFormat(cmd, proc)
	if err != nil {
		return err
	}
	if sessionID == "" {
		return errfmt.Errorf("session ID is required (--session)")
	}

	ctx, params, err := resolveCertIssueParams(proc, projectRoot, sessionID, cmd, flags)
	if err != nil {
		return err
	}

	store, err := openStore(ctx)
	if err != nil {
		return errfmt.Errorf("open secret store: %w", err)
	}

	issued, err := pki.IssueAgentCert(ctx, store, projectRoot, pki.AgentCertRequest{
		ProjectID: params.projectID,
		AccountID: params.accountID,
		SeatID:    params.seatID,
		SessionID: sessionID,
		Roles:     params.roles,
		TTL:       params.ttl,
	})
	if err != nil {
		return errfmt.Errorf("issue agent certificate: %w", err)
	}

	certPath, keyPath, err := writeIssuedCertFiles(params.outDir, issued)
	if err != nil {
		return err
	}

	claims, err := pki.ParseAgentCertClaims(issued.Certificate)
	if err != nil {
		return errfmt.Errorf("parse issued certificate claims: %w", err)
	}

	payload := certIssuePayload{
		ProjectID: claims.ProjectID,
		AccountID: claims.AccountID,
		SeatID:    claims.SeatID,
		SessionID: claims.SessionID,
		Roles:     claims.Roles,
		Serial:    issued.Certificate.SerialNumber.String(),
		CertPath:  certPath,
		KeyPath:   keyPath,
		NotBefore: issued.Certificate.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:  issued.Certificate.NotAfter.UTC().Format(time.RFC3339),
	}

	return writeCertIssueOutput(cmd.OutOrStdout(), format, payload)
}

func writeIssuedCertFiles(outDir string, issued *pki.IssuedAgentCert) (string, string, error) {
	if err := fileutil.MkdirAll(outDir, paths.DirPerm700); err != nil {
		return "", "", errfmt.Errorf("create certificate output directory: %w", err)
	}
	certPath := filepath.Join(outDir, certFileName)
	keyPath := filepath.Join(outDir, keyFileName)
	if err := fileutil.WriteFileAtomic(certPath, issued.CertPEM, paths.FilePerm644); err != nil {
		return "", "", errfmt.Errorf("write certificate file: %w", err)
	}
	if err := fileutil.WriteFileAtomic(keyPath, issued.KeyPEM, paths.FilePerm600); err != nil {
		return "", "", errfmt.Errorf("write private key file: %w", err)
	}
	return certPath, keyPath, nil
}

func runCertInspect(cmd *cobra.Command, args []string, proc *cli.Processor) error {
	var flags clipkg.FlagBag
	format, err := normalizeCertFormat(flags.String(cmd, certFlagFormat))
	if err != nil {
		return err
	}

	certPath := strings.TrimSpace(args[0])
	raw, err := fileutil.ReadFile(certPath)
	if err != nil {
		return errfmt.Errorf("read certificate %q: %w", certPath, err)
	}

	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return errfmt.Errorf("invalid PEM certificate in %q (unparsed bytes=%d)", certPath, len(rest))
	}

	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return errfmt.Errorf("parse X.509 certificate: %w", err)
	}

	claims, err := pki.ParseAgentCertClaims(leaf)
	if err != nil {
		return errfmt.Errorf("parse ZQK certificate claims: %w", err)
	}

	caVerified := false
	if proc != nil && strings.TrimSpace(proc.ProjectRoot()) != "" {
		if _, pool, caErr := pki.LoadProjectCA(proc.ProjectRoot()); caErr == nil && pool != nil {
			if _, verifyErr := pki.VerifyAgentCert(leaf, pool, time.Now().UTC()); verifyErr == nil {
				caVerified = true
			}
		}
	}

	sum := sha256.Sum256(leaf.Raw)
	payload := certInspectPayload{
		CertPath:    certPath,
		ProjectID:   claims.ProjectID,
		AccountID:   claims.AccountID,
		SeatID:      claims.SeatID,
		SessionID:   claims.SessionID,
		Roles:       claims.Roles,
		Serial:      leaf.SerialNumber.String(),
		Subject:     leaf.Subject.String(),
		Issuer:      leaf.Issuer.String(),
		Fingerprint: hex.EncodeToString(sum[:]),
		NotBefore:   leaf.NotBefore.UTC().Format(time.RFC3339),
		NotAfter:    leaf.NotAfter.UTC().Format(time.RFC3339),
		Expired:     time.Now().UTC().After(leaf.NotAfter),
		CAVerified:  caVerified,
	}

	return writeCertInspectOutput(cmd.OutOrStdout(), format, payload)
}

func runCertRevoke(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
	projectRoot, sessionID, format, flags, err := resolveCertProjectAndFormat(cmd, proc)
	if err != nil {
		return err
	}
	serial := strings.TrimSpace(flags.String(cmd, certFlagSerial))
	reason := strings.TrimSpace(flags.String(cmd, certFlagReason))

	if sessionID == "" && serial == "" {
		return errfmt.Errorf("at least one of --session or --serial is required")
	}
	if reason == "" {
		reason = "revoked by operator"
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)

	revokedPath := revocationListPath(projectRoot)
	list, err := loadRevocationList(revokedPath)
	if err != nil {
		return err
	}
	list.Entries = append(list.Entries, revocationEntry{
		SessionID: sessionID,
		Serial:    serial,
		Reason:    reason,
		RevokedAt: nowStr,
	})
	if err := saveRevocationList(revokedPath, list); err != nil {
		return err
	}

	sessionUpdated := false
	if sessionID != "" {
		ctx, sec, sp := procStorageTuple(proc)
		if sp != nil {
			if _, readErr := sp.Read(ctx, sec, sessionID); readErr == nil {
				updates := map[string]any{
					objects.FieldKeyStatus: zqksession.StatusCompleted,
				}
				if err := sp.Update(ctx, sec, sessionID, updates); err != nil {
					return errfmt.Errorf("update session %q revocation state: %w", sessionID, err)
				}
				sessionUpdated = true
			}
		}
	}

	payload := certRevokePayload{
		SessionID:      sessionID,
		Serial:         serial,
		Reason:         reason,
		RevokedAt:      nowStr,
		RevokedPath:    revokedPath,
		SessionUpdated: sessionUpdated,
	}

	return writeCertRevokeOutput(cmd.OutOrStdout(), format, payload)
}

func validateActiveSessionObj(sessionID string, sessionObj map[string]any) error {
	if revoked, ok := sessionObj[objects.FieldKeyRevoked].(bool); ok && revoked {
		return errfmt.Errorf("session %q is revoked", sessionID)
	}
	if status, ok := sessionObj[objects.FieldKeyStatus].(string); ok {
		trimmed := strings.TrimSpace(status)
		if strings.EqualFold(trimmed, "revoked") {
			return errfmt.Errorf("session %q is revoked", sessionID)
		}
		if trimmed != "" && !strings.EqualFold(trimmed, "active") {
			return errfmt.Errorf("session %q is not active (status=%s)", sessionID, trimmed)
		}
	}
	return nil
}

func revocationListPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, "pki", revokedFileName)
}

func loadRevocationList(path string) (revocationList, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return revocationList{}, nil
		}
		return revocationList{}, errfmt.Errorf("read revocation list: %w", err)
	}
	var list revocationList
	if len(data) == 0 {
		return list, nil
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return revocationList{}, errfmt.Errorf("parse revocation list: %w", err)
	}
	return list, nil
}

func saveRevocationList(path string, list revocationList) error {
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		return errfmt.Errorf("create PKI directory: %w", err)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return errfmt.Errorf("marshal revocation list: %w", err)
	}
	data = append(data, '\n')
	if err := fileutil.WriteFileAtomic(path, data, paths.FilePerm644); err != nil {
		return errfmt.Errorf("write revocation list: %w", err)
	}
	return nil
}

func isSessionRevokedInList(projectRoot, sessionID string) (bool, error) {
	list, err := loadRevocationList(revocationListPath(projectRoot))
	if err != nil {
		return false, err
	}
	for _, entry := range list.Entries {
		if entry.SessionID != "" && entry.SessionID == sessionID {
			return true, nil
		}
	}
	return false, nil
}

func normalizeCertFormat(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		return certFormatText, nil
	}
	switch f {
	case certFormatText, certFormatTable, certFormatJSON, certFormatYAML:
		return f, nil
	default:
		return "", errfmt.Errorf("unsupported format %q (expected text, table, json, or yaml)", raw)
	}
}

func writeCertIssueOutput(w io.Writer, format string, payload certIssuePayload) error {
	switch format {
	case certFormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case certFormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	case certFormatTable, certFormatText:
		_, err := fmt.Fprintf(
			w,
			"Issued Agent Certificate\n  Project ID:  %s\n  Account ID:  %s\n  Seat ID:     %s\n  Session ID:  %s\n  Roles:       %s\n  Serial:      %s\n  Cert Path:   %s\n  Key Path:    %s\n  Valid Until: %s\n",
			payload.ProjectID,
			payload.AccountID,
			payload.SeatID,
			payload.SessionID,
			strings.Join(payload.Roles, ","),
			payload.Serial,
			payload.CertPath,
			payload.KeyPath,
			payload.NotAfter,
		)
		return err
	default:
		return errfmt.Errorf("unsupported format %q", format)
	}
}

func writeCertInspectOutput(w io.Writer, format string, payload certInspectPayload) error {
	switch format {
	case certFormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case certFormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	case certFormatTable, certFormatText:
		_, err := fmt.Fprintf(
			w,
			"Agent Certificate Claims\n  Cert Path:   %s\n  Project ID:  %s\n  Account ID:  %s\n  Seat ID:     %s\n  Session ID:  %s\n  Roles:       %s\n  Serial:      %s\n  Subject:     %s\n  Issuer:      %s\n  Fingerprint: %s\n  Valid From:  %s\n  Valid Until: %s\n  Expired:     %t\n  CA Verified: %t\n",
			payload.CertPath,
			payload.ProjectID,
			payload.AccountID,
			payload.SeatID,
			payload.SessionID,
			strings.Join(payload.Roles, ","),
			payload.Serial,
			payload.Subject,
			payload.Issuer,
			payload.Fingerprint,
			payload.NotBefore,
			payload.NotAfter,
			payload.Expired,
			payload.CAVerified,
		)
		return err
	default:
		return errfmt.Errorf("unsupported format %q", format)
	}
}

func writeCertRevokeOutput(w io.Writer, format string, payload certRevokePayload) error {
	switch format {
	case certFormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	case certFormatYAML:
		data, err := yaml.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	case certFormatTable, certFormatText:
		_, err := fmt.Fprintf(
			w,
			"Certificate/Session Revoked\n  Session ID:      %s\n  Serial:          %s\n  Reason:          %s\n  Revoked At:      %s\n  Revoked Path:    %s\n  Session Updated: %t\n",
			payload.SessionID,
			payload.Serial,
			payload.Reason,
			payload.RevokedAt,
			payload.RevokedPath,
			payload.SessionUpdated,
		)
		return err
	default:
		return errfmt.Errorf("unsupported format %q", format)
	}
}
