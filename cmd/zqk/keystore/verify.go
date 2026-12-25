package keystore

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	verifyAlgorithmEd25519 = "Ed25519"

	containmentStatusExternal  = "external"
	containmentStatusInProject = "in_project"
	containmentStatusUnchecked = "unchecked"

	keypairMatchMatched    = "matched"
	keypairMatchMismatched = "mismatched"
	keypairMatchInvalidPub = "invalid_public_key"
	keypairMatchSkipped    = "skipped"
	keypairMatchUnverified = "unverified"

	checkNamePrivateKeyIntegrity = "private_key_integrity"
	checkNameFilePermissions     = "file_permissions"
	checkNameContainment         = "out_of_project_containment"
	checkNamePublicKeyMatch      = "public_key_match"

	ed25519PublicKeyHexLen = ed25519.PublicKeySize * 2
	verifyProbePayload     = "zqk-keystore-verify-ed25519-self-test-v1"
)

// KeystoreVerifyCheck records the outcome of a single keystore verification invariant.
type KeystoreVerifyCheck struct {
	Name        string `json:"name" yaml:"name"`
	Passed      bool   `json:"passed" yaml:"passed"`
	Detail      string `json:"detail" yaml:"detail"`
	Remediation string `json:"remediation,omitempty" yaml:"remediation,omitempty"`
}

// KeystoreVerifyReport is the structured output of `zqk keystore verify`.
// It never includes raw private key bytes, seeds, or PEM blocks.
type KeystoreVerifyReport struct {
	Verified          bool                  `json:"verified" yaml:"verified"`
	KeyPath           string                `json:"key_path" yaml:"key_path"`
	PublicKeyPath     string                `json:"public_key_path,omitempty" yaml:"public_key_path,omitempty"`
	ProjectRoot       string                `json:"project_root,omitempty" yaml:"project_root,omitempty"`
	Algorithm         string                `json:"algorithm" yaml:"algorithm"`
	Fingerprint       string                `json:"fingerprint,omitempty" yaml:"fingerprint,omitempty"`
	PublicKeyHex      string                `json:"public_key_hex,omitempty" yaml:"public_key_hex,omitempty"`
	Permissions       string                `json:"permissions,omitempty" yaml:"permissions,omitempty"`
	ContainmentStatus string                `json:"containment_status" yaml:"containment_status"`
	KeypairMatch      string                `json:"keypair_match" yaml:"keypair_match"`
	Checks            []KeystoreVerifyCheck `json:"checks" yaml:"checks"`
	Remediations      []string              `json:"remediations,omitempty" yaml:"remediations,omitempty"`
}

// VerifyKeystoreOptions configures an Ed25519 keystore verification run.
type VerifyKeystoreOptions struct {
	KeyPath       string
	PublicKeyPath string
	ProjectRoot   string
}

// NewVerifyCmd creates `zqk keystore verify` to audit Ed25519 auditor/approver keypairs.
func NewVerifyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewKeystoreVerifyCommandBuilder()
	cli.AddCommonFlags(cmd)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runVerify
	return cmd
}

func runVerify(cmd *cobra.Command, _ []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		var flags clipkg.FlagBag
		keyFlag := flags.String(cmd, "key")
		pubFlag := flags.String(cmd, "pub")
		projectRootFlag := flags.String(cmd, "project-root")
		if err := flags.Err(); err != nil {
			return err
		}

		projectRoot := strings.TrimSpace(projectRootFlag)
		if projectRoot == emptyValue {
			projectRoot = strings.TrimSpace(proc.ProjectRoot())
		}

		report, err := verifyEd25519Keystore(VerifyKeystoreOptions{
			KeyPath:       keyFlag,
			PublicKeyPath: pubFlag,
			ProjectRoot:   projectRoot,
		})
		if err != nil {
			return err
		}

		if writeErr := writeVerifyReport(cmd, proc.Format(), report); writeErr != nil {
			return writeErr
		}
		if !report.Verified {
			failedCount := countFailedChecks(report.Checks)
			return errfmt.Errorf("keystore verification failed (%d check(s) failed)", failedCount)
		}
		return nil
	})(cmd, nil)
}

func verifyEd25519Keystore(opts VerifyKeystoreOptions) (KeystoreVerifyReport, error) {
	resolvedKey := guard.ResolveApproverKeyPath(opts.KeyPath)
	if resolvedKey == emptyValue {
		return KeystoreVerifyReport{}, errfmt.Errorf(
			"ed25519 private key path is required (pass --key or set %s)",
			zqkenv.ApproverKey().Name(),
		)
	}

	resolvedPub := expandOptionalKeyPath(opts.PublicKeyPath)
	report := KeystoreVerifyReport{
		KeyPath:           resolvedKey,
		PublicKeyPath:     resolvedPub,
		ProjectRoot:       strings.TrimSpace(opts.ProjectRoot),
		Algorithm:         verifyAlgorithmEd25519,
		ContainmentStatus: containmentStatusUnchecked,
		KeypairMatch:      keypairMatchSkipped,
	}

	derivedPub, integrityCheck := verifyPrivateKeyIntegrity(resolvedKey)
	report.Checks = append(report.Checks, integrityCheck)
	if len(derivedPub) == ed25519.PublicKeySize {
		report.Fingerprint = formatPublicKeyFingerprint(derivedPub)
		report.PublicKeyHex = hex.EncodeToString(derivedPub)
	}

	permStr, permCheck := verifyKeyFilePermissions(resolvedKey)
	report.Permissions = permStr
	report.Checks = append(report.Checks, permCheck)

	containmentStatus, containmentCheck := verifyKeyContainment(report.ProjectRoot, resolvedKey)
	report.ContainmentStatus = containmentStatus
	report.Checks = append(report.Checks, containmentCheck)

	if resolvedPub != emptyValue {
		matchStatus, matchCheck := verifyPublicKeyMatch(derivedPub, resolvedPub)
		report.KeypairMatch = matchStatus
		report.Checks = append(report.Checks, matchCheck)
	} else if !integrityCheck.Passed {
		report.KeypairMatch = keypairMatchUnverified
	}

	allPassed := true
	for _, chk := range report.Checks {
		if !chk.Passed {
			allPassed = false
			if chk.Remediation != emptyValue {
				report.Remediations = append(report.Remediations, chk.Remediation)
			}
		}
	}
	report.Verified = allPassed
	return report, nil
}

func verifyPrivateKeyIntegrity(keyPath string) (ed25519.PublicKey, KeystoreVerifyCheck) {
	priv, err := guard.LoadEd25519PrivateKeyFile(keyPath)
	if err != nil {
		return nil, KeystoreVerifyCheck{
			Name:        checkNamePrivateKeyIntegrity,
			Passed:      false,
			Detail:      err.Error(),
			Remediation: "Provide a valid Ed25519 private key in PKCS#8 PEM, 128-char hex key, 64-char hex seed, or raw 64-byte format",
		}
	}

	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, KeystoreVerifyCheck{
			Name:        checkNamePrivateKeyIntegrity,
			Passed:      false,
			Detail:      "loaded Ed25519 key failed public key derivation",
			Remediation: "Regenerate the Ed25519 keypair and re-verify",
		}
	}

	probe := []byte(verifyProbePayload)
	sig := ed25519.Sign(priv, probe)
	if !ed25519.Verify(pub, probe, sig) {
		return nil, KeystoreVerifyCheck{
			Name:        checkNamePrivateKeyIntegrity,
			Passed:      false,
			Detail:      "Ed25519 private key failed sign/verify self-check",
			Remediation: "Regenerate the Ed25519 keypair; existing key bytes are inconsistent",
		}
	}

	return pub, KeystoreVerifyCheck{
		Name:   checkNamePrivateKeyIntegrity,
		Passed: true,
		Detail: "valid Ed25519 private key (sign/verify self-check passed)",
	}
}

func verifyKeyFilePermissions(keyPath string) (string, KeystoreVerifyCheck) {
	info, err := fileutil.Stat(keyPath)
	if err != nil {
		return emptyValue, KeystoreVerifyCheck{
			Name:        checkNameFilePermissions,
			Passed:      false,
			Detail:      fmt.Sprintf("unable to stat private key file: %v", err),
			Remediation: fmt.Sprintf("Ensure %s exists and is readable with mode 0600", keyPath),
		}
	}
	if info.IsDir() {
		return fmt.Sprintf("%04o", info.Mode().Perm()), KeystoreVerifyCheck{
			Name:        checkNameFilePermissions,
			Passed:      false,
			Detail:      "key path points to a directory, expected a regular file",
			Remediation: "Pass the path to an Ed25519 private key file with --key",
		}
	}

	perm := info.Mode().Perm()
	permStr := fmt.Sprintf("%04o", perm)
	if runtime.GOOS != "windows" && perm&^paths.FilePerm600 != 0 {
		return permStr, KeystoreVerifyCheck{
			Name:        checkNameFilePermissions,
			Passed:      false,
			Detail:      fmt.Sprintf("private key file mode %s exceeds 0600 (group/other/exec bits set)", permStr),
			Remediation: fmt.Sprintf("Restrict permissions with: chmod 0600 %s", keyPath),
		}
	}

	return permStr, KeystoreVerifyCheck{
		Name:   checkNameFilePermissions,
		Passed: true,
		Detail: fmt.Sprintf("file mode %s satisfies 0600 owner-only boundary", permStr),
	}
}

func verifyKeyContainment(projectRoot, keyPath string) (string, KeystoreVerifyCheck) {
	if projectRoot == emptyValue {
		return containmentStatusUnchecked, KeystoreVerifyCheck{
			Name:   checkNameContainment,
			Passed: true,
			Detail: "no project root resolved; containment check skipped",
		}
	}

	if err := guard.EnsureExternalKeyPath(projectRoot, keyPath); err != nil {
		return containmentStatusInProject, KeystoreVerifyCheck{
			Name:        checkNameContainment,
			Passed:      false,
			Detail:      err.Error(),
			Remediation: fmt.Sprintf("Move private key outside project root %s (e.g. ~/.config/zqk/approver.key) or run '%s'", projectRoot, paths.CLIUsage("keystore", "migrate-auditor")),
		}
	}

	return containmentStatusExternal, KeystoreVerifyCheck{
		Name:   checkNameContainment,
		Passed: true,
		Detail: fmt.Sprintf("private key resides outside project root %s", projectRoot),
	}
}

func verifyPublicKeyMatch(derivedPub ed25519.PublicKey, pubPath string) (string, KeystoreVerifyCheck) {
	if len(derivedPub) != ed25519.PublicKeySize {
		return keypairMatchUnverified, KeystoreVerifyCheck{
			Name:        checkNamePublicKeyMatch,
			Passed:      false,
			Detail:      "cannot compare public key because private key failed integrity check",
			Remediation: "Fix private key integrity errors before verifying public/private keypair match",
		}
	}

	expectedPub, err := loadEd25519PublicKeyFile(pubPath)
	if err != nil {
		return keypairMatchInvalidPub, KeystoreVerifyCheck{
			Name:        checkNamePublicKeyMatch,
			Passed:      false,
			Detail:      err.Error(),
			Remediation: "Provide a valid Ed25519 public key in PKIX PEM, 64-char hex, or raw 32-byte format",
		}
	}

	if subtle.ConstantTimeCompare(derivedPub, expectedPub) != 1 {
		return keypairMatchMismatched, KeystoreVerifyCheck{
			Name:        checkNamePublicKeyMatch,
			Passed:      false,
			Detail:      fmt.Sprintf("public key %s does not match derived key fingerprint %s", pubPath, formatPublicKeyFingerprint(derivedPub)),
			Remediation: "Verify that --key and --pub belong to the same Ed25519 keypair or regenerate the public key from the private key",
		}
	}

	return keypairMatchMatched, KeystoreVerifyCheck{
		Name:   checkNamePublicKeyMatch,
		Passed: true,
		Detail: fmt.Sprintf("public key %s matches derived Ed25519 keypair", pubPath),
	}
}

func loadEd25519PublicKeyFile(pubPath string) (ed25519.PublicKey, error) {
	data, err := fileutil.ReadFile(pubPath)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 public key %s", pubPath).Wrap(err)
	}
	return parseEd25519PublicKeyBytes(data, pubPath)
}

func parseEd25519PublicKeyBytes(data []byte, source string) (ed25519.PublicKey, error) {
	if block, rest := pem.Decode(data); block != nil && len(rest) < len(data) {
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errfmt.Newf("parse PKIX ed25519 public key %s", source).Wrap(err)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return nil, errfmt.Errorf("public key %s is not an Ed25519 public key", source)
		}
		return pub, nil
	}

	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == ed25519PublicKeyHexLen {
		raw, err := hex.DecodeString(trimmed)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	if len(data) == ed25519.PublicKeySize {
		keyCopy := make(ed25519.PublicKey, ed25519.PublicKeySize)
		copy(keyCopy, data)
		return keyCopy, nil
	}

	return nil, errfmt.Errorf(
		"unsupported ed25519 public key format in %s (expected PKIX PEM, 64-char hex, or raw 32-byte key)",
		source,
	)
}

func formatPublicKeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func expandOptionalKeyPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return emptyValue
	}
	return guard.ResolveApproverKeyPath(trimmed)
}

func countFailedChecks(checks []KeystoreVerifyCheck) int {
	failed := 0
	for _, chk := range checks {
		if !chk.Passed {
			failed++
		}
	}
	return failed
}

func writeVerifyReport(cmd *cobra.Command, format cli.OutputFormat, report KeystoreVerifyReport) error {
	switch format {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, report)
	default:
		return cli.WriteOutput(cmd, formatVerifyReportText(report))
	}
}

func formatVerifyReportText(report KeystoreVerifyReport) []byte {
	var buf strings.Builder
	if report.Verified {
		buf.WriteString("Keystore Ed25519 Verification: PASS\n\n")
	} else {
		buf.WriteString("Keystore Ed25519 Verification: FAIL\n\n")
	}

	fmt.Fprintf(&buf, "Key Path:    %s\n", report.KeyPath)
	if report.PublicKeyPath != emptyValue {
		fmt.Fprintf(&buf, "Public Key:  %s\n", report.PublicKeyPath)
	}
	fmt.Fprintf(&buf, "Algorithm:   %s\n", report.Algorithm)
	if report.Fingerprint != emptyValue {
		fmt.Fprintf(&buf, "Fingerprint: %s\n", report.Fingerprint)
	}
	if report.Permissions != emptyValue {
		fmt.Fprintf(&buf, "Permissions: %s\n", report.Permissions)
	}
	fmt.Fprintf(&buf, "Containment: %s\n", report.ContainmentStatus)
	fmt.Fprintf(&buf, "Keypair:     %s\n", report.KeypairMatch)

	buf.WriteString("\nChecks:\n")
	for _, chk := range report.Checks {
		status := "PASS"
		if !chk.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(&buf, "  [%s] %s: %s\n", status, chk.Name, chk.Detail)
		if !chk.Passed && chk.Remediation != emptyValue {
			fmt.Fprintf(&buf, "         remediation: %s\n", chk.Remediation)
		}
	}
	return []byte(buf.String())
}
