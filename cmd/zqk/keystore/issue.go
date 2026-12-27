package keystore

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewIssueCmd creates keystore issue — generate a unique API key for an ACC seat.
// wire CLI spec + codegen when keystore group is migrated.
func NewIssueCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Issue a unique API key for an account seat",
		"Generate a one-time ZQK_API_KEY for an ACC-* account, store only its",
		"fingerprint in keystore + account.tokens, and optionally write a local seating",
		"file for orchestrate/sync-loop injection.",
		"",
		"The plaintext key is printed once (and written under .zqk/seating/credentials/",
		"unless --no-seating-file). It cannot be retrieved later — rotate to replace.",
	).
		AddExample("Issue a key for a swarm worker account", "%s keystore issue --account-id ACC-… --title \"swarm_worker_1\"").
		AddExample("JSON (includes API key once)", "%s keystore issue --account-id ACC-… --title seat --format json").
		ExcludeCommonFlags()

	// add .zqk/cli/specs/keystore/issue_command.yaml + codegen.
	issueCmd := &cobra.Command{
		Use:   "issue [flags]",
		Short: "Issue a unique API key for an account seat",
		RunE:  runIssue,
	}

	helpBuilder.ApplyToCommand(issueCmd)
	cli.AddCommonFlags(issueCmd)

	issueCmd.Flags().String("account-id", "", "ACC-* account to bind the key to (required)")
	issueCmd.Flags().String("title", "", "Title for the keystore entry (required)")
	issueCmd.Flags().String("description", "", "Optional description")
	issueCmd.Flags().String("expires-at", "", "Optional expiration (RFC3339)")
	issueCmd.Flags().Bool("no-seating-file", false, "Do not write .zqk/seating/credentials/<account-id>")
	markRequiredFlags(issueCmd, "account-id", "title")

	return issueCmd
}

func runIssue(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
		var bag clipkg.FlagBag
		accountID := bag.String(cmd, "account-id")
		title := bag.String(cmd, "title")
		description := bag.String(cmd, "description")
		expiresAt := bag.String(cmd, "expires-at")
		noSeating := bag.Bool(cmd, "no-seating-file")
		if err := bag.Err(); err != nil {
			return err
		}

		accountID = strings.TrimSpace(accountID)
		if err := validateIssueAccountID(accountID); err != nil {
			return err
		}
		if err := validateExpiresAt(expiresAt); err != nil {
			return err
		}

		secCtx := proc.SecurityContext()
		if err := authorizeIssueForAccount(secCtx, accountID); err != nil {
			return err
		}

		issuedCode, err := generateSeatCode()
		if err != nil {
			return err
		}
		fingerprintHash := authcred.HashIdentity(issuedCode)

		entry := map[string]any{
			objects.FieldKeyKind:           objects.KindKeystoreEntry,
			objects.FieldKeyTitle:          title,
			objects.FieldKeyAccountID:      accountID,
			objects.FieldKeyKeyType:        "api_key",
			objects.FieldKeyCredentialHash: fingerprintHash,
			objects.FieldKeySalt:           "",
			objects.FieldKeyRevoked:        false,
			objects.FieldKeyStatus:         objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
			objects.FieldKeyOriginProject:  validation.DefaultOriginProject,
			objects.FieldKeyOriginSystem:   validation.DefaultOriginSystem,
		}
		if description != "" {
			entry[objects.FieldKeyDescription] = description
		}
		if expiresAt != "" {
			entry[objects.FieldKeyExpiresAt] = expiresAt
		}

		keyID, err := createKeystoreEntry(proc, entry)
		if err != nil {
			return err
		}

		if err := appendAccountTokenFingerprint(proc, accountID, keyID, fingerprintHash, expiresAt); err != nil {
			proc.Logger().LogWarning(fmt.Sprintf("keystore entry %s created but account.tokens update failed: %v", keyID, err))
		}

		seatingPath := ""
		if !noSeating {
			if err := authcred.WriteSeatKey(proc.ProjectRoot(), accountID, issuedCode); err != nil {
				return errfmt.Newf("write seating key").Wrap(err)
			}
			seatingPath = authcred.SeatKeyPath(proc.ProjectRoot(), accountID)
		}

		result := map[string]any{
			objects.FieldKeyID:        keyID,
			objects.FieldKeyAccountID: accountID,
			objects.FieldKeyKeyType:   "api_key",
			objects.FieldKeyTitle:     title,
			"api_key":                 issuedCode,
			"fingerprint":             fingerprintHash,
			"seating_file":            seatingPath,
			"env_hint":                fmt.Sprintf("%s=%s", zqkenv.APIKey(), issuedCode),
		}

		switch cli.GetFormat(cmd) {
		case "json", "yaml":
			return cli.FormatOutput(cmd, result)
		default:
			var buf strings.Builder
			buf.WriteString(strutil.GlyphSuccessEmoji + " API key issued (plaintext shown once)\n\n")
			fmt.Fprintf(&buf, "Key ID:       %s\n", keyID)
			fmt.Fprintf(&buf, "Account:      %s\n", accountID)
			fmt.Fprintf(&buf, "Fingerprint:  %s\n", fingerprintHash)
			fmt.Fprintf(&buf, "API Key:      %s\n", issuedCode)
			if seatingPath != "" {
				fmt.Fprintf(&buf, "Seating file: %s\n", seatingPath)
			}
			buf.WriteString("\nExport for this seat:\n")
			fmt.Fprintf(&buf, "  export %s=%s\n", zqkenv.APIKey(), issuedCode)
			return cli.WriteOutput(cmd, []byte(buf.String()))
		}
	})(cmd, args)
}

func validateIssueAccountID(accountID string) error {
	if !strings.HasPrefix(accountID, "ACC-") {
		return errfmt.Errorf("account-id must be ACC-* form")
	}
	if strings.ContainsAny(accountID, `/\`) || strings.Contains(accountID, "..") || filepath.Base(accountID) != accountID {
		return errfmt.Errorf("invalid account-id %q: path traversal characters are not permitted", accountID)
	}
	return nil
}

func validateExpiresAt(expiresAt string) error {
	trimmed := strings.TrimSpace(expiresAt)
	if trimmed == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, trimmed); err != nil {
		return errfmt.Errorf("invalid expires-at timestamp %q: must be RFC3339 format", expiresAt)
	}
	return nil
}

func authorizeIssueForAccount(secCtx *pkgctx.SecurityContext, accountID string) error {
	if secCtx == nil {
		return errfmt.Errorf("missing security context")
	}
	if secCtx.AccountID == pkgctx.SystemAccountID || secCtx.AccountID == accountID {
		return nil
	}
	for _, role := range secCtx.Roles {
		if role == "admin" {
			return nil
		}
	}
	return errfmt.Errorf("permission denied: only admins (or the account owner) can issue keys for %s", accountID)
}

func generateSeatCode() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errfmt.Newf("generate key").Wrap(err)
	}
	return authcred.AgentPrefix + hex.EncodeToString(b[:]), nil
}

func appendAccountTokenFingerprint(proc *cli.Processor, accountID, keyID, fingerprint, expiresAt string) error {
	systemCtx := pkgctx.NewSystemSecurityContext()
	opCtx := proc.OperationContext()
	sp := proc.Storage()
	acc, err := sp.Read(opCtx, systemCtx, accountID)
	if err != nil {
		return errfmt.Newf("read account %s", accountID).Wrap(err)
	}
	var tokens []any
	if existing, ok := acc[objects.FieldKeyTokens].([]any); ok {
		tokens = append(tokens, existing...)
	}
	tokens = append(tokens, authcred.TokenFingerprintMeta(keyID, fingerprint, expiresAt))
	acc[objects.FieldKeyTokens] = tokens
	if err := sp.Update(opCtx, systemCtx, accountID, acc); err != nil {
		return errfmt.Newf("update account tokens").Wrap(err)
	}
	return nil
}
