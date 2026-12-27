package broker

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgbroker "github.com/zqk-os/zqk/pkg/broker"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("forced yaml marshal error")
}

type fakeFileInfoNoSys struct {
	name string
	mode fs.FileMode
}

func (f fakeFileInfoNoSys) Name() string       { return f.name }
func (f fakeFileInfoNoSys) Size() int64        { return 0 }
func (f fakeFileInfoNoSys) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfoNoSys) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfoNoSys) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfoNoSys) Sys() any           { return nil }

func newBoundaryBrokerCmd(projectRoot string) *cobra.Command {
	cmd, out := newBoundaryBrokerCmdWithBuf(projectRoot)
	_ = out
	return cmd
}

func newBoundaryBrokerCmdWithBuf(projectRoot string) (*cobra.Command, *bytes.Buffer) {
	cmd := &cobra.Command{Use: "test"}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if projectRoot != "" {
		cli.SetContext(cmd, cli.ContextForProjectRoot(projectRoot))
	}
	return cmd, &out
}

func TestBrokerAuditAndHelpers_BoundaryBranches(t *testing.T) {
	assert.Equal(t, "unknown", firstErrorDetail(pkgbroker.AuditVerifyReport{}))
	assert.Equal(t, "log", locationLabel(pkgbroker.AuditVerifyFinding{Index: -1, Line: 0, RequestID: ""}))

	projectRoot := t.TempDir()

	// Missing "verify" flag
	cmdNoVerify := newBoundaryBrokerCmd(projectRoot)
	require.Error(t, executeAuditCmd(cmdNoVerify, nil))

	// Has "verify" flag, missing "json" flag
	cmdNoJSON := newBoundaryBrokerCmd(projectRoot)
	cmdNoJSON.Flags().Bool("verify", true, "")
	require.Error(t, executeAuditCmd(cmdNoJSON, nil))

	// VerifyAuditChain fails closed when projectRoot is empty, and executeAuditCmd surfaces unreadable log failure
	_, initErr := VerifyAuditChain("")
	require.Error(t, initErr)
	assert.Contains(t, initErr.Error(), "audit log initialization failed")

	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	cmdBadRoot := newBoundaryBrokerCmd(blockingFile)
	cmdBadRoot.Flags().Bool("verify", true, "")
	cmdBadRoot.Flags().Bool("json", false, "")
	err := executeAuditCmd(cmdBadRoot, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broker audit verification failed")

	// Empty project root fails BuildAuditTailReport NewAuditLog
	_, tailErr := BuildAuditTailReport("", AuditTailInput{Limit: 5}, time.Now().UTC())
	require.Error(t, tailErr)
	assert.Contains(t, tailErr.Error(), "audit log initialization failed")
}

func TestBrokerAuditTail_MissingFlagBoundaries(t *testing.T) {
	projectRoot := t.TempDir()

	cases := []struct {
		name  string
		setup func(*cobra.Command)
	}{
		{"missing limit", func(_ *cobra.Command) {}},
		{"missing subject", func(c *cobra.Command) { c.Flags().Int("limit", 10, "") }},
		{"missing capability", func(c *cobra.Command) {
			c.Flags().Int("limit", 10, "")
			c.Flags().String("subject", "", "")
		}},
		{"missing since", func(c *cobra.Command) {
			c.Flags().Int("limit", 10, "")
			c.Flags().String("subject", "", "")
			c.Flags().String("capability", "", "")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newBoundaryBrokerCmd(projectRoot)
			tc.setup(cmd)
			require.Error(t, executeAuditTailCmd(cmd, nil))
		})
	}
}

func TestBrokerDoctor_MissingFlagsAndCorruptGrantStore(t *testing.T) {
	projectRoot := t.TempDir()

	// Missing "socket" flag
	cmdNoSock := newBoundaryBrokerCmd(projectRoot)
	require.Error(t, executeDoctorCmd(cmdNoSock, nil))

	// Has "socket", missing "json"
	cmdNoJSON := newBoundaryBrokerCmd(projectRoot)
	cmdNoJSON.Flags().String("socket", "", "")
	require.Error(t, executeDoctorCmd(cmdNoJSON, nil))

	// ownerUIDFromFileInfo returns false when Sys() is nil
	uid, ok := ownerUIDFromFileInfo(fakeFileInfoNoSys{name: "sock", mode: os.ModeSocket | 0o600})
	assert.False(t, ok)
	assert.Equal(t, -1, uid)

	// Corrupt grant file in capability_grants dir forces ListCapabilityGrants error
	grantsDir := filepath.Join(guard.GuardDir(projectRoot), "capability_grants")
	require.NoError(t, fileutil.MkdirAll(grantsDir, 0o700))
	require.NoError(t, fileutil.WriteFile(filepath.Join(grantsDir, "CGR-corrupt.json"), []byte("{not-json"), 0o600))

	report := &DoctorReport{}
	diag := diagnoseGrants(projectRoot, report)
	assert.Equal(t, checkFail, diag.Status)
	assert.NotEmpty(t, report.Failures)

	// Same corrupt store triggers RevokeCapabilityGrant list error path
	_, revErr := RevokeCapabilityGrant(projectRoot, "CGR-corrupt", "ops", "cleanup", time.Now().UTC())
	require.Error(t, revErr)
	assert.Contains(t, revErr.Error(), "list capability grants")

	// Empty projectRoot triggers NewCapabilityGrantStore error in RevokeCapabilityGrant
	_, emptyRevErr := RevokeCapabilityGrant("", "CGR-001", "ops", "cleanup", time.Now().UTC())
	require.Error(t, emptyRevErr)
	assert.Contains(t, emptyRevErr.Error(), "open capability grant store")
}

func TestBrokerGrantsListAndRevoke_MissingFlagAndFormatBoundaries(t *testing.T) {
	projectRoot := t.TempDir()

	// formatGrantTarget with PersonaRef
	target := formatGrantTarget(GrantListItem{PersonaRef: "PER-AGENT", Role: "builder"})
	assert.Contains(t, target, "persona=PER-AGENT")
	assert.Contains(t, target, "role=builder")

	// executeGrantsListCmd missing status, capability, principal
	listCases := []struct {
		name  string
		setup func(*cobra.Command)
	}{
		{"missing status", func(_ *cobra.Command) {}},
		{"missing capability", func(c *cobra.Command) { c.Flags().String("status", "", "") }},
		{"missing principal", func(c *cobra.Command) {
			c.Flags().String("status", "", "")
			c.Flags().String("capability", "", "")
		}},
		{"missing json in emitBrokerReport", func(c *cobra.Command) {
			c.Flags().String("status", "", "")
			c.Flags().String("capability", "", "")
			c.Flags().String("principal", "", "")
		}},
	}
	for _, tc := range listCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newBoundaryBrokerCmd(projectRoot)
			tc.setup(cmd)
			require.Error(t, executeGrantsListCmd(cmd, nil))
		})
	}

	// executeGrantsRevokeCmd missing reason flag
	cmdRev := newBoundaryBrokerCmd(projectRoot)
	require.Error(t, executeGrantsRevokeCmd(cmdRev, []string{"CGR-123"}))
}

func TestBrokerGrantsIssue_MissingFlagsAndDefaults(t *testing.T) {
	projectRoot := t.TempDir()

	flagOrder := []string{
		"subject", "persona", "role", "capability", "lifetime",
		"expires", "image-prefix", "network-mode", "reason", "key",
	}
	for missingIdx := range flagOrder {
		t.Run("missing_"+flagOrder[missingIdx], func(t *testing.T) {
			cmd := newBoundaryBrokerCmd(projectRoot)
			for i := 0; i < missingIdx; i++ {
				cmd.Flags().String(flagOrder[i], "", "")
			}
			require.Error(t, executeGrantsIssueCmd(cmd, nil))
		})
	}

	// parseGrantIssueLifetime empty defaults to once
	lt, err := parseGrantIssueLifetime("  ")
	require.NoError(t, err)
	assert.Equal(t, guard.LifetimeOnce, lt)

	// IssueBrokerCapabilityGrant with zero time and empty IssuedBy
	keys := setupBrokerSigningKeys(t)
	keyPath := keys.pemPath

	report, err := IssueBrokerCapabilityGrant(projectRoot, GrantIssueInput{
		Subject:    "agent-seat-boundary",
		Capability: "container.build",
		Lifetime:   "",
		KeyPath:    keyPath,
		IssuedBy:   "",
	}, time.Time{})
	require.NoError(t, err)
	assert.Equal(t, "agent-seat-boundary", report.Subject)
	assert.NotEmpty(t, report.IssuedBy)

	// printGrantIssueHuman covers Subject branch
	cmdOut, buf := newBoundaryBrokerCmdWithBuf(projectRoot)
	printGrantIssueHuman(cmdOut, report)
	assert.Contains(t, buf.String(), "Subject:     agent-seat-boundary")

	// NewCapabilityGrantStore error when projectRoot is a regular file
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	_, storeErr := IssueBrokerCapabilityGrant(blockingFile, GrantIssueInput{
		Subject:    "agent-1",
		Capability: "container.build",
		KeyPath:    keyPath,
	}, time.Now().UTC())
	require.Error(t, storeErr)
	assert.Contains(t, storeErr.Error(), "open capability grant store")
}

func TestBrokerGrantsShow_BoundaryErrorsAndHumanExpiry(t *testing.T) {
	projectRoot := t.TempDir()

	// executeGrantsShowCmd with wrong flag type for trusted-key
	cmdBadFlag := newBoundaryBrokerCmd(projectRoot)
	cmdBadFlag.Flags().Int("trusted-key", 1, "")
	require.Error(t, executeGrantsShowCmd(cmdBadFlag, []string{"CGR-1"}))

	// Nonexistent trusted key path
	_, keyErr := InspectCapabilityGrant(projectRoot, "CGR-1", []string{filepath.Join(projectRoot, "missing.pub")}, time.Now().UTC())
	require.Error(t, keyErr)
	assert.Contains(t, keyErr.Error(), "load trusted ed25519 keys")

	// Empty projectRoot fails NewCapabilityGrantStore
	_, storeErr := InspectCapabilityGrant("", "CGR-1", nil, time.Now().UTC())
	require.Error(t, storeErr)
	assert.Contains(t, storeErr.Error(), "open capability grant store")

	// verifyGrantSignatureForShow fail-closed checks
	_, _, _, err := verifyGrantSignatureForShow(&guard.CapabilityGrant{ID: "CGR-1", KeyID: ""}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing key_id")

	_, _, _, err = verifyGrantSignatureForShow(&guard.CapabilityGrant{ID: "CGR-1", KeyID: "k1", Signature: ""}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsigned")

	_, _, _, err = verifyGrantSignatureForShow(&guard.CapabilityGrant{ID: "CGR-1", KeyID: "k1", Signature: "abcd"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid ed25519 signature length")

	// printGrantShowHuman with non-nil ExpiresAt
	exp := time.Date(2028, 1, 2, 3, 4, 5, 0, time.UTC)
	cmdOut, buf := newBoundaryBrokerCmdWithBuf(projectRoot)
	printGrantShowHuman(cmdOut, GrantShowReport{
		ID:                 "CGR-1",
		Status:             "active",
		Capability:         "container.build",
		Lifetime:           "until",
		IssuedBy:           "ops",
		IssuedAt:           exp.Add(-time.Hour),
		ExpiresAt:          &exp,
		KeyID:              "kid",
		SignatureAlgorithm: sigAlgorithmEd25519,
		SignatureStatus:    sigStatusVerified,
		SignatureVerified:  true,
	})
	assert.Contains(t, buf.String(), "Expires At:   2028-01-02T03:04:05Z")
}

func TestBrokerServe_FlagAndWorkspaceAndKeyBoundaries(t *testing.T) {
	projectRoot := t.TempDir()

	// executeServeCmd missing socket, runtime, wrong trusted-key, wrong quiet, nil ctx
	cmd1 := newBoundaryBrokerCmd(projectRoot)
	require.Error(t, executeServeCmd(cmd1, nil))

	cmd2 := newBoundaryBrokerCmd(projectRoot)
	cmd2.Flags().String("socket", "", "")
	require.Error(t, executeServeCmd(cmd2, nil))

	cmd3 := newBoundaryBrokerCmd(projectRoot)
	cmd3.Flags().String("socket", "", "")
	cmd3.Flags().String("runtime", "", "")
	cmd3.Flags().Int("trusted-key", 1, "")
	require.Error(t, executeServeCmd(cmd3, nil))

	cmd4 := newBoundaryBrokerCmd(projectRoot)
	cmd4.Flags().String("socket", "", "")
	cmd4.Flags().String("runtime", "", "")
	cmd4.Flags().StringSlice("trusted-key", nil, "")
	cmd4.Flags().String(cli.FlagQuiet, "not-bool", "")
	require.Error(t, executeServeCmd(cmd4, nil))

	// nil cmd.Context() hits fallback to context.Background() and fails fast on uninitialized workspace
	cmdNilCtx := newBoundaryBrokerCmd(projectRoot)
	cmdNilCtx.Flags().String("socket", "", "")
	cmdNilCtx.Flags().String("runtime", "", "")
	cmdNilCtx.Flags().StringSlice("trusted-key", nil, "")
	require.Error(t, executeServeCmd(cmdNilCtx, nil))

	// RunServe with nil context normalizes to background and fails fast on empty projectRoot
	require.Error(t, RunServe(nil, ServeOptions{ProjectRoot: ""}, nil)) //nolint:staticcheck // intentionally testing nil context guard

	// validateInitializedWorkspace ENOTDIR error when projectRoot is a regular file
	blockingFile := filepath.Join(t.TempDir(), "file-root")
	require.NoError(t, fileutil.WriteFile(blockingFile, []byte("x"), 0o600))
	_, wsErr := validateInitializedWorkspace(blockingFile)
	require.Error(t, wsErr)
	assert.Contains(t, wsErr.Error(), "stat workspace data dir")

	// validateServeSocketOverride rejects control characters
	require.Error(t, validateServeSocketOverride("/tmp/bad\nsocket.sock"))
}

func TestBrokerServe_TrustedKeysAndOutputFormatBoundaries(t *testing.T) {
	projectRoot := t.TempDir()

	// trusted_keys is a regular file -> ReadDir fails
	guardDir := guard.GuardDir(projectRoot)
	require.NoError(t, fileutil.MkdirAll(guardDir, 0o700))
	keysPath := filepath.Join(guardDir, serveTrustedKeysDirName)
	require.NoError(t, fileutil.WriteFile(keysPath, []byte("not-a-dir"), 0o600))
	_, err := loadTrustedEd25519Keys(projectRoot, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read trusted keys directory")

	// Replace with directory containing a subdir, non-.pub file, and blank extra path
	require.NoError(t, os.Remove(keysPath))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(keysPath, "nested"), 0o700))
	require.NoError(t, fileutil.WriteFile(filepath.Join(keysPath, "ignore.txt"), []byte("x"), 0o600))
	keys, err := loadTrustedEd25519Keys(projectRoot, []string{"   "})
	require.NoError(t, err)
	assert.Empty(t, keys)

	// Invalid .pub inside trusted_keys directory triggers load error
	require.NoError(t, fileutil.WriteFile(filepath.Join(keysPath, "bad.pub"), []byte("not-a-key"), 0o600))
	_, err = loadTrustedEd25519Keys(projectRoot, nil)
	require.Error(t, err)

	// loadEd25519PublicKey: missing file and non-Ed25519 (ECDSA) PKIX PEM
	_, err = loadEd25519PublicKey(filepath.Join(t.TempDir(), "missing.pub"))
	require.Error(t, err)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	ecPubPath := filepath.Join(t.TempDir(), "ecdsa.pub")
	require.NoError(t, fileutil.WriteFile(ecPubPath, pemBytes, 0o600))
	_, err = loadEd25519PublicKey(ecPubPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an Ed25519 public key")

	// isBrokerQuiet without flag
	quiet, err := isBrokerQuiet(&cobra.Command{})
	require.NoError(t, err)
	assert.False(t, quiet)

	// resolveBrokerOutputFormat / emitStructuredBrokerReport flag type errors
	cmdBadJSON := &cobra.Command{}
	cmdBadJSON.Flags().String("json", "not-bool", "")
	require.Error(t, emitStructuredBrokerReport(cmdBadJSON, map[string]string{}, func() {}))

	cmdBadFormat := &cobra.Command{}
	cmdBadFormat.Flags().Bool(cli.FlagFormat, false, "")
	require.NoError(t, cmdBadFormat.Flags().Set(cli.FlagFormat, "true"))
	_, err = resolveBrokerOutputFormat(cmdBadFormat)
	require.Error(t, err)

	// printYAML marshal error
	cmdYAML := newBoundaryBrokerCmd(projectRoot)
	require.Error(t, cli.PrintYAML(cmdYAML, failingYAMLMarshaler{}))
}
