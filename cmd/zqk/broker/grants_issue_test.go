package broker

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type ed25519TestKeys struct {
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	keyID    string
	pemPath  string
	hexPath  string
	seedPath string
	rawPath  string
}

func setupBrokerSigningKeys(t *testing.T) ed25519TestKeys {
	t.Helper()
	pub, priv, err := guard.GenerateEd25519KeyPair()
	require.NoError(t, err)
	keyDir := t.TempDir()

	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	pemPath := filepath.Join(keyDir, "approver.pem")
	require.NoError(t, fileutil.WriteFile(pemPath, pemBytes, paths.FilePerm600))

	hexPath := filepath.Join(keyDir, "approver.hex")
	require.NoError(t, fileutil.WriteFile(hexPath, []byte(hex.EncodeToString(priv)+"\n"), paths.FilePerm600))

	seedPath := filepath.Join(keyDir, "approver.seed")
	require.NoError(t, fileutil.WriteFile(seedPath, []byte(hex.EncodeToString(priv.Seed())), paths.FilePerm600))

	rawPath := filepath.Join(keyDir, "approver.raw")
	require.NoError(t, fileutil.WriteFile(rawPath, priv, paths.FilePerm600))

	return ed25519TestKeys{
		pub:      pub,
		priv:     priv,
		keyID:    guard.Ed25519KeyID(pub),
		pemPath:  pemPath,
		hexPath:  hexPath,
		seedPath: seedPath,
		rawPath:  rawPath,
	}
}

func newIsolatedGrantsIssueWorkspace(t *testing.T) (string, ed25519TestKeys) {
	t.Helper()
	projectRoot := initBrokerTestWorkspace(t)
	keys := setupBrokerSigningKeys(t)
	t.Setenv(zqkenv.ApproverKey().Name(), "")
	t.Setenv(zqkenv.TraySigningKey().Name(), "")
	return projectRoot, keys
}

func assertGrantIssueErrorCases(t *testing.T, projectRoot string, cases []struct {
	name    string
	args    []string
	wantErr string
}) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, runErr := runBrokerCmd(t, projectRoot, tc.args...)
			require.Error(t, runErr)
			assert.Contains(t, runErr.Error(), tc.wantErr)
		})
	}
}

func TestBrokerGrantsIssue_SignedGrantAndSignatureVerification(t *testing.T) {
	projectRoot, keys := newIsolatedGrantsIssueWorkspace(t)
	t.Setenv(zqkenv.AccountID().Name(), "ACC-APPROVER")

	out, err := runBrokerCmd(t, projectRoot, "grants", "issue",
		"--subject", "agent-seat-1",
		"--capability", "container.build",
		"--lifetime", "once",
		"--image-prefix", "ghcr.io/zqk/",
		"--network-mode", "none",
		"--reason", "release build",
		"--key", keys.pemPath,
		"--format", "json",
	)
	require.NoError(t, err)
	assert.NotContains(t, out, "PRIVATE KEY")
	assert.NotContains(t, out, `"signature"`)

	var issued GrantIssueReport
	require.NoError(t, json.Unmarshal([]byte(out), &issued), out)
	assert.True(t, strings.HasPrefix(issued.ID, capabilityGrantIDPrefix))
	assert.Equal(t, string(guard.CapabilityStatusActive), issued.Status)
	assert.Equal(t, "container.build", issued.Capability)
	assert.Equal(t, "agent-seat-1", issued.Subject)
	assert.Equal(t, string(guard.LifetimeOnce), issued.Lifetime)
	assert.Equal(t, "release build", issued.Reason)
	assert.Equal(t, keys.keyID, issued.KeyID)
	assert.Equal(t, "ACC-APPROVER", issued.IssuedBy)
	assert.Equal(t, "ghcr.io/zqk/", issued.Constraints[constraintKeyImagePrefix])
	assert.Equal(t, "none", issued.Constraints[constraintKeyNetworkMode])

	trusted := map[string]ed25519.PublicKey{keys.keyID: keys.pub}
	store, err := guard.NewCapabilityGrantStore(projectRoot, trusted)
	require.NoError(t, err)
	grants, err := store.ListCapabilityGrants(guard.CapabilityGrantFilter{})
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, issued.ID, grants[0].ID)
	require.NoError(t, guard.VerifyCapabilityGrantSignature(grants[0], trusted))
}

func TestBrokerGrantsIssue_ListAndRevokeRoundTrip(t *testing.T) {
	projectRoot, keys := newIsolatedGrantsIssueWorkspace(t)
	t.Setenv(zqkenv.ApproverKey().Name(), keys.hexPath)
	t.Setenv(zqkenv.AccountID().Name(), "ACC-OPS")

	yamlOut, err := runBrokerCmd(t, projectRoot, "grants", "issue",
		"--subject", "agent-seat-2",
		"--capability", "container.pull",
		"--lifetime", "standing",
		"--reason", "pull base images",
		"--format", "yaml",
	)
	require.NoError(t, err)
	var issued GrantIssueReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &issued), yamlOut)
	require.True(t, strings.HasPrefix(issued.ID, capabilityGrantIDPrefix))
	assert.Equal(t, "standing", issued.Lifetime)

	listed := runGrantsListJSON(t, projectRoot, "--status", "active", "--capability", "container.pull")
	require.Equal(t, 1, listed.Count)
	assert.Equal(t, issued.ID, listed.Grants[0].ID)
	assert.Equal(t, "agent-seat-2", listed.Grants[0].Principal)

	revokeOut, err := runBrokerCmd(t, projectRoot, "grants", "revoke", issued.ID, "--reason", "roundtrip complete", "--json")
	require.NoError(t, err)
	var rev GrantRevokeReport
	require.NoError(t, json.Unmarshal([]byte(revokeOut), &rev), revokeOut)
	assert.Equal(t, issued.ID, rev.GrantID)
	assert.Equal(t, "revoked", rev.Status)

	revokedList := runGrantsListJSON(t, projectRoot, "--status", "revoked")
	require.Equal(t, 1, revokedList.Count)
	assert.Equal(t, issued.ID, revokedList.Grants[0].ID)
}

func TestBrokerGrantsIssue_LifetimesKeyFormatsAndTableOutput(t *testing.T) {
	projectRoot, keys := newIsolatedGrantsIssueWorkspace(t)

	t.Run("until lifetime with duration and human table output", func(t *testing.T) {
		out, err := runBrokerCmd(t, projectRoot, "grants", "issue",
			"--persona", "PER-BUILDER",
			"--role", "builder",
			"--capability", "container.run",
			"--lifetime", "until",
			"--expires", "2h",
			"--reason", "bounded build window",
			"--key", keys.seedPath,
		)
		require.NoError(t, err)
		assert.Contains(t, out, "Capability grant issued: CGR-")
		assert.Contains(t, out, "Capability:  container.run")
		assert.Contains(t, out, "Persona:     PER-BUILDER")
		assert.Contains(t, out, "Role:        builder")
		assert.Contains(t, out, "Lifetime:    until")
		assert.Contains(t, out, "Expires At:")
	})

	t.Run("until lifetime with RFC3339 timestamp and raw 64-byte key", func(t *testing.T) {
		future := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
		out, err := runBrokerCmd(t, projectRoot, "grants", "issue",
			"--subject", "agent-seat-3",
			"--capability", "container.build",
			"--lifetime", "until",
			"--expires", future.Format(time.RFC3339),
			"--key", keys.rawPath,
			"--json",
		)
		require.NoError(t, err)
		var issued GrantIssueReport
		require.NoError(t, json.Unmarshal([]byte(out), &issued), out)
		require.NotNil(t, issued.ExpiresAt)
		assert.True(t, issued.ExpiresAt.Equal(future))
	})
}

func TestBrokerGrantsIssue_ValidationBoundariesFailClosed(t *testing.T) {
	projectRoot, keys := newIsolatedGrantsIssueWorkspace(t)
	pastTimestamp := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)

	assertGrantIssueErrorCases(t, projectRoot, []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"blank subject fails closed", []string{"grants", "issue", "--capability", "container.build", "--key", keys.pemPath}, "non-blank --subject"},
		{"blank capability fails closed", []string{"grants", "issue", "--subject", "agent-1", "--key", keys.pemPath}, "valid non-blank --capability"},
		{"capability missing dot fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "docker", "--key", keys.pemPath}, "expected <domain>.<action>"},
		{"capability invalid chars fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build;rm", "--key", keys.pemPath}, "segments must contain only"},
		{"invalid lifetime fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--lifetime", "forever", "--key", keys.pemPath}, "invalid --lifetime"},
		{"until without expires fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--lifetime", "until", "--key", keys.pemPath}, "requires a future --expires"},
		{"until with past RFC3339 fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--lifetime", "until", "--expires", pastTimestamp, "--key", keys.pemPath}, "must be in the future"},
		{"until with negative duration fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--lifetime", "until", "--expires", "-10m", "--key", keys.pemPath}, "must be positive"},
		{"unparseable expires fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--lifetime", "until", "--expires", "tomorrow", "--key", keys.pemPath}, "invalid --expires"},
		{"host network mode fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.run", "--network-mode", "host", "--key", keys.pemPath}, "host networking is unconditionally denied"},
		{"whitespace image-prefix fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.run", "--image-prefix", "ghcr.io/ bad", "--key", keys.pemPath}, "invalid --image-prefix"},
		{"whitespace network-mode fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.run", "--network-mode", "bad net", "--key", keys.pemPath}, "invalid --network-mode"},
	})
}

func TestBrokerGrantsIssue_KeyBoundariesFailClosed(t *testing.T) {
	projectRoot, keys := newIsolatedGrantsIssueWorkspace(t)

	inProjectKey := filepath.Join(projectRoot, "forbidden-in-project.pem")
	pemBytes, err := fileutil.ReadFile(keys.pemPath)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(inProjectKey, pemBytes, paths.FilePerm600))

	corruptKey := filepath.Join(t.TempDir(), "corrupt.key")
	require.NoError(t, fileutil.WriteFile(corruptKey, []byte("not-a-valid-key"), paths.FilePerm600))

	corruptPEM := filepath.Join(t.TempDir(), "corrupt.pem")
	require.NoError(t, fileutil.WriteFile(corruptPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("bad-der")}), paths.FilePerm600))

	assertGrantIssueErrorCases(t, projectRoot, []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"missing signing key fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build"}, "ed25519 signing key is required"},
		{"in-project signing key fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--key", inProjectKey}, "must reside outside project root"},
		{"missing signing key file fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--key", filepath.Join(t.TempDir(), "missing.pem")}, "read ed25519 private key"},
		{"corrupt signing key format fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--key", corruptKey}, "unsupported ed25519 private key format"},
		{"corrupt PEM signing key fails closed", []string{"grants", "issue", "--subject", "agent-1", "--capability", "container.build", "--key", corruptPEM}, "parse PKCS8 ed25519 private key"},
	})
}
