package system

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	credentialsPermsInsecureObjID    = "CREDENTIALS-PERMISSIONS-INSECURE"
	credentialsSignatureTamperedID   = "CREDENTIALS-SIGNATURE-TAMPERED"
	credentialsUnsignedTamperedObjID = "CREDENTIALS-UNSIGNED-TAMPERED"
)

// checkCredentialsIntegrity validates the project-local .zqk/credentials file against
// unsafe file permissions, tampered/expired/cross-project signed envelopes, and
// out-of-band bare ACC-* rewrites when an out-of-tree signing key is active (#1918).
func checkCredentialsIntegrity(projectRoot string) []CheckResult {
	if projectRoot == emptyValue {
		return nil
	}
	credPath := paths.CredentialsPath(projectRoot)
	if !fileutil.IsRegularFile(credPath) {
		return nil
	}

	fixCmd := paths.CLIUsage("system init --force")
	if permErr := authcred.CheckCredentialFilePermissions(credPath); permErr != nil {
		return []CheckResult{
			{
				ObjectID:   credentialsPermsInsecureObjID,
				ObjectKind: "system",
				FilePath:   credPath,
				Issues: []Issue{
					{
						Tier:        1,
						Category:    categoryIntegrity,
						Message:     fmt.Sprintf("SECURITY VIOLATION: %v. Tighten permissions to 0600 (`chmod 600 %s`).", permErr, credPath),
						AutoFixable: false,
						FixCommand:  fmt.Sprintf("chmod 600 %s", credPath),
					},
				},
			},
		}
	}

	// Always read directly from disk (never via mtime-cached ReadCredentialToken)
	// so same-tick in-place credential tampering cannot hit a stale cache entry.
	rawBytes, readErr := fileutil.ReadFile(credPath)
	if readErr != nil {
		return nil
	}
	raw := strings.TrimSpace(string(rawBytes))
	if raw == emptyValue {
		return nil
	}

	if authcred.IsSignedCredentialEnvelope(raw) {
		if _, err := authcred.VerifyCredentialEnvelope(raw, projectRoot); err != nil {
			remedyCmd := fixCmd
			msg := fmt.Sprintf("SECURITY VIOLATION: Project credentials file %s failed cryptographic verification (%v). Re-authenticate via `%s`.", credPath, err, fixCmd)
			if hint := authcred.RecoveryHintForCredentialError(err); hint != emptyValue {
				remedyCmd = paths.CLIUsage("auth", "rebind", "--confirm")
				msg = fmt.Sprintf("SECURITY VIOLATION: Project credentials file %s failed cryptographic verification (%v). Recovery: %s.", credPath, err, hint)
			}
			return []CheckResult{
				{
					ObjectID:   credentialsSignatureTamperedID,
					ObjectKind: "system",
					FilePath:   credPath,
					Issues: []Issue{
						{
							Tier:        1,
							Category:    categoryIntegrity,
							Message:     msg,
							AutoFixable: false,
							FixCommand:  remedyCmd,
						},
					},
				},
			}
		}
		return nil
	}

	if authcred.IsBareAccountToken(raw) && authcred.HasCredentialSigningKey() {
		return []CheckResult{
			{
				ObjectID:   credentialsUnsignedTamperedObjID,
				ObjectKind: "system",
				FilePath:   credPath,
				Issues: []Issue{
					{
						Tier:        1,
						Category:    categoryIntegrity,
						Message:     fmt.Sprintf("SECURITY VIOLATION: Project credentials file %s contains an unsigned bare account ID while an out-of-tree signing key is active (possible out-of-band tampering). Re-authenticate via `%s`.", credPath, fixCmd),
						AutoFixable: false,
						FixCommand:  fixCmd,
					},
				},
			},
		}
	}

	return nil
}

// appendCredentialsIntegrityResults appends Layer-0 credential integrity violations for workspace checks.
func appendCredentialsIntegrityResults(cmd *cobra.Command, projectRoot string, results []CheckResult) []CheckResult {
	if projectRoot == emptyValue {
		return results
	}
	if cmd != nil {
		args := cmd.Flags().Args()
		isWorkspaceCheck := len(args) == 0 || (len(args) == 1 && args[0] == "all")
		if !isWorkspaceCheck {
			return results
		}
	}
	if credResults := checkCredentialsIntegrity(projectRoot); len(credResults) > 0 {
		results = append(results, credResults...)
	}
	return results
}
