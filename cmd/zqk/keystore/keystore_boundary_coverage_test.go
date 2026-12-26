package keystore

import (
	"bytes"
	"context"
	"encoding/pem"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func newBareCommonCmd(requireStorage bool) *cobra.Command {
	cmd := &cobra.Command{Use: "bare"}
	cli.AddCommonFlags(cmd)
	cli.RequireStorage(cmd, requireStorage)
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	return cmd
}

func TestKeystoreFlagParseAndMarkRequiredBoundaries(t *testing.T) {
	// Exercise markRequiredFlags error logging on unknown flag name.
	bare := &cobra.Command{Use: "bare"}
	markRequiredFlags(bare, "nonexistent-required-flag")

	if _, err := parseCreateFlags(bare); err == nil {
		t.Fatal("expected parseCreateFlags error on command missing flags")
	}
	if _, err := parseRotateFlags(bare); err == nil {
		t.Fatal("expected parseRotateFlags error on command missing flags")
	}

	tmpDir, storageProvider, systemCtx := setupCycle104KeystoreTest(t)
	require.NotNil(t, storageProvider)
	require.NotNil(t, systemCtx)
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	sysCmdCtx := pkgctx.WithSecurityContext(context.Background(), systemCtx)

	require.Error(t, runCreate(newBareCommonCmd(false), nil))
	require.Error(t, runIssue(newBareCommonCmd(false), nil))
	require.Error(t, runList(newBareCommonCmd(false), nil))
	require.Error(t, runRotate(newBareCommonCmd(false), []string{"KEY-BOUNDARY-1"}))
	require.Error(t, runAudit(newBareCommonCmd(false), nil))
	require.Error(t, runVerify(newBareCommonCmd(false), nil))
	require.Error(t, runMigrateAuditor(newBareCommonCmd(false), nil))

	// Invalid --expires-at in create and issue CLI handlers.
	createCmd := NewCreateCmd()
	_, createErr := executeCycle104Cmd(createCmd, sysCmdCtx, []string{
		"--account-id", "ACC-BOUNDARY-001",
		"--key-type", "api_key",
		"--credential", "tok-secret",
		"--title", "Bad Expiry",
		"--expires-at", "not-a-timestamp",
	})
	require.Error(t, createErr)
	assert.Contains(t, createErr.Error(), "invalid expires-at")

	issueCmd := NewIssueCmd()
	_, issueErr := executeCycle104Cmd(issueCmd, sysCmdCtx, []string{
		"--account-id", "ACC-BOUNDARY-001",
		"--title", "Bad Issue Expiry",
		"--expires-at", "not-a-timestamp",
	})
	require.Error(t, issueErr)
	assert.Contains(t, issueErr.Error(), "invalid expires-at")

	// runAudit write error when --output points to an existing directory.
	outDir := filepath.Join(tmpDir, "audit-output-is-dir")
	require.NoError(t, fileutil.MkdirAll(outDir, paths.DirPerm755))
	auditCmd := NewAuditCmd()
	auditCmd.SetErr(new(bytes.Buffer))
	auditCmd.SetArgs([]string{"--output", outDir})
	require.Error(t, auditCmd.Execute())
}

func TestKeystoreIssueAndMigrateAuditorErrorBoundaries(t *testing.T) {
	tmpDir, storageProvider, systemCtx := setupCycle104KeystoreTest(t)
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	ctx := pkgctx.NewSystemContext()

	accID := "ACC-ISSUE-BOUNDARY-001"
	seedCycle104Account(t, storageProvider, ctx, systemCtx, accID, "issue_boundary_user")
	sysCmdCtx := pkgctx.WithSecurityContext(context.Background(), systemCtx)

	// Issue with description + expires-at twice so appendAccountTokenFingerprint appends to existing tokens.
	for _, title := range []string{"First Seat", "Second Seat"} {
		cmd := NewIssueCmd()
		_, err := executeCycle104Cmd(cmd, sysCmdCtx, []string{
			"--account-id", accID,
			"--title", title,
			"--description", "Boundary test description",
			"--expires-at", "2030-01-01T00:00:00Z",
			"--no-seating-file",
		})
		require.NoError(t, err)
	}

	// Issue for missing account logs warning on appendAccountTokenFingerprint and still succeeds with --no-seating-file.
	missingAccCmd := NewIssueCmd()
	_, err := executeCycle104Cmd(missingAccCmd, sysCmdCtx, []string{
		"--account-id", "ACC-NO-SUCH-ACCOUNT-999",
		"--title", "Orphan Seat Key",
		"--no-seating-file",
	})
	require.NoError(t, err)

	// Block seating credentials directory with a regular file so WriteSeatKey fails.
	seatingParent := filepath.Join(tmpDir, paths.ProjectDataDir, "seating")
	require.NoError(t, fileutil.MkdirAll(seatingParent, paths.DirPerm700))
	seatingBlocker := filepath.Join(tmpDir, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.WriteFile(seatingBlocker, []byte("blocker"), paths.FilePerm600))

	blockedCmd := NewIssueCmd()
	_, blockedErr := executeCycle104Cmd(blockedCmd, sysCmdCtx, []string{
		"--account-id", accID,
		"--title", "Blocked Seating Write",
	})
	require.Error(t, blockedErr)
	assert.Contains(t, blockedErr.Error(), "write seating key")

	// MigrateAuditor error path when destination is inside the project root.
	localKey := qa.DefaultAuditorPrivKeyPath(tmpDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(localKey), paths.DirPerm700))
	_, err = qa.NewAuditorSigner(localKey)
	require.NoError(t, err)

	migrateCmd := NewMigrateAuditorCmd()
	_, migrateErr := executeCycle104Cmd(migrateCmd, sysCmdCtx, []string{
		"--dest", filepath.Join(tmpDir, "inside-repo.priv"),
	})
	require.Error(t, migrateErr)
}

func TestKeystoreAuditBoundaryConditions(t *testing.T) {
	isolateAuditorEnv(t)

	// Empty project root and negative/explicit positive MaxAge durations.
	_, err := EvaluateKeystorePosture(AuditOptions{ProjectRoot: "   "})
	require.Error(t, err)

	root := t.TempDir()
	_, err = EvaluateKeystorePosture(AuditOptions{ProjectRoot: root, MaxAge: -time.Hour})
	require.Error(t, err)

	report, err := EvaluateKeystorePosture(AuditOptions{
		ProjectRoot: root,
		MaxAge:      48 * time.Hour,
		Entries: []map[string]any{
			{
				objects.FieldKeyID:     "KEY-REVOKED-STATUS",
				objects.FieldKeyStatus: "revoked",
			},
			{
				objects.FieldKeyID:        12345, // non-string exercises stringField fallback
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyExpiresAt: 999,
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, AuditStatusPass, report.Status)
	assert.Equal(t, "48h0m0s", report.MaxAge)

	// Subdirectory inside seating credentials dir is skipped cleanly.
	credDir := filepath.Join(root, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Join(credDir, "nested-dir"), paths.DirPerm700))
	findings := checkSeatingCredentialPermissions(root)
	require.Len(t, findings, 1)
	assert.Equal(t, AuditStatusPass, findings[0].Status)

	// Regular file at seating credentials path triggers ReadDir non-IsNotExist failure.
	fileCredRoot := t.TempDir()
	fileCredPath := filepath.Join(fileCredRoot, paths.ProjectDataDir, authcred.SeatingCredentialsDir)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(fileCredPath), paths.DirPerm700))
	require.NoError(t, fileutil.WriteFile(fileCredPath, []byte("not-a-dir"), paths.FilePerm600))
	failFindings := checkSeatingCredentialPermissions(fileCredRoot)
	require.Len(t, failFindings, 1)
	assert.Equal(t, AuditStatusFail, failFindings[0].Status)

	// auditFileMode0600 on missing file returns Fail.
	missingFinding := auditFileMode0600(AuditCheckAuditorKeyPermissions, filepath.Join(root, "does-not-exist"), "key")
	assert.Equal(t, AuditStatusFail, missingFinding.Status)
}

func TestKeystoreVerifyBoundaryConditions(t *testing.T) {
	fix := newEd25519Fixture(t)
	root := t.TempDir()
	extDir := t.TempDir()

	// Missing private key file exercises Stat error in verifyKeyFilePermissions.
	missingKey := filepath.Join(extDir, "missing.key")
	permStr, permChk := verifyKeyFilePermissions(missingKey)
	assert.Empty(t, permStr)
	assert.False(t, permChk.Passed)

	// Directory passed as private key exercises info.IsDir branch.
	dirPerm, dirChk := verifyKeyFilePermissions(extDir)
	assert.NotEmpty(t, dirPerm)
	assert.False(t, dirChk.Passed)

	// Empty project root skips containment check cleanly.
	status, contChk := verifyKeyContainment("", missingKey)
	assert.Equal(t, containmentStatusUnchecked, status)
	assert.True(t, contChk.Passed)

	// Corrupt derivedPub with explicit pubPath exercises verifyPublicKeyMatch unverified branch.
	pubPath := filepath.Join(root, "valid.pub")
	require.NoError(t, fileutil.WriteFile(pubPath, fix.pkixPEM, paths.FilePerm644))
	matchStatus, matchChk := verifyPublicKeyMatch(nil, pubPath)
	assert.Equal(t, keypairMatchUnverified, matchStatus)
	assert.False(t, matchChk.Passed)

	// Missing public key file, invalid PKIX PEM, and unsupported short bytes.
	_, err := loadEd25519PublicKeyFile(filepath.Join(root, "no-such.pub"))
	require.Error(t, err)

	badPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("not-der")})
	_, err = parseEd25519PublicKeyBytes(badPEM, "bad.pem")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse PKIX")

	_, err = parseEd25519PublicKeyBytes([]byte("short-bytes"), "short.pub")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported ed25519 public key format")

	// formatVerifyReportText with PublicKeyPath set and failed check.
	rendered := string(formatVerifyReportText(KeystoreVerifyReport{
		Verified:          false,
		KeyPath:           missingKey,
		PublicKeyPath:     pubPath,
		Algorithm:         verifyAlgorithmEd25519,
		ContainmentStatus: containmentStatusUnchecked,
		KeypairMatch:      keypairMatchUnverified,
		Checks:            []KeystoreVerifyCheck{matchChk},
	}))
	assert.Contains(t, rendered, "Public Key:")
	assert.Contains(t, rendered, "Verification: FAIL")

	// runVerify with explicit --project-root and --output pointing to a directory triggers writeVerifyReport error.
	t.Setenv("ZQK_PROJECT_ROOT", root)
	privPath := filepath.Join(extDir, "valid.key")
	require.NoError(t, fileutil.WriteFile(privPath, fix.pkcs8PEM, paths.FilePerm600))
	outDir := filepath.Join(root, "verify-out-dir")
	require.NoError(t, fileutil.MkdirAll(outDir, paths.DirPerm755))

	verifyCmd := NewVerifyCmd()
	verifyCmd.SetErr(new(bytes.Buffer))
	verifyCmd.SetArgs([]string{"--key", privPath, "--project-root", root, "--output", outDir})
	require.Error(t, verifyCmd.Execute())
}
