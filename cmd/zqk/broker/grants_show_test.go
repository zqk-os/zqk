package broker

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/guard"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func writeTrustedPubKeyPEM(t *testing.T, dir, filename string, pub ed25519.PublicKey) string {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(dir, 0o755))
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	block := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	path := filepath.Join(dir, filename)
	require.NoError(t, fileutil.WriteFile(path, block, 0o600))
	return path
}

func runGrantsShowJSON(t *testing.T, projectRoot, grantID string, extra ...string) (GrantShowReport, string, error) {
	t.Helper()
	args := append([]string{"grants", "show", grantID, "--json"}, extra...)
	out, err := runBrokerCmd(t, projectRoot, args...)
	var report GrantShowReport
	if err == nil {
		require.NoError(t, json.Unmarshal([]byte(out), &report), out)
	}
	return report, out, err
}

func TestBrokerGrantsShow_ActiveRevokedExpiredConsumedAndVerified(t *testing.T) {
	f := newGrantFixture(t)

	// Install trusted public key in .zqk/guard/trusted_keys/
	var pub ed25519.PublicKey
	for _, k := range f.trusted {
		pub = k
	}
	trustedDir := filepath.Join(guard.GuardDir(f.projectRoot), serveTrustedKeysDirName)
	writeTrustedPubKeyPEM(t, trustedDir, "approver.pub", pub)

	active := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability:  "container.build",
		Principal:   "agent-seat-1",
		PersonaRef:  "PER-BUILDER",
		Role:        "builder",
		Lifetime:    guard.LifetimeStanding,
		Constraints: map[string]any{"image_prefix": "ghcr.io/zqk/", "network_mode": "none"},
		Reason:      "Release build authorization",
	})
	revoked := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.run",
		Principal:  "agent-seat-2",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "Temporary debug",
	})
	_, err := f.store.RevokeCapabilityGrant(revoked.ID, "ops-approver", "rotated")
	require.NoError(t, err)

	expired := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.pull",
		Principal:  "agent-seat-3",
		Lifetime:   guard.LifetimeUntil,
		Now:        time.Now().UTC().Add(-2 * time.Hour),
		ExpiresIn:  time.Hour,
		Reason:     "Expired pull window",
	})
	consumed := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-once",
		Lifetime:   guard.LifetimeOnce,
		Reason:     "Single build",
	})
	_, err = f.store.VerifyAndAuthorize(context.Background(), guard.CapabilityAuthRequest{
		Capability: "container.build",
		Principal:  "agent-once",
	})
	require.NoError(t, err)

	// Active grant with full metadata + Ed25519 verified
	rep, rawJSON, err := runGrantsShowJSON(t, f.projectRoot, active.ID)
	require.NoError(t, err)
	assert.Equal(t, active.ID, rep.ID)
	assert.Equal(t, "active", rep.Status)
	assert.Equal(t, "container.build", rep.Capability)
	assert.Equal(t, "agent-seat-1", rep.Subject)
	assert.Equal(t, "PER-BUILDER", rep.PersonaRef)
	assert.Equal(t, "builder", rep.Role)
	assert.Equal(t, "standing", rep.Lifetime)
	assert.Equal(t, "Release build authorization", rep.Reason)
	assert.Equal(t, "ghcr.io/zqk/", rep.Constraints["image_prefix"])
	assert.Equal(t, "none", rep.Constraints["network_mode"])
	assert.True(t, rep.SignatureVerified)
	assert.Equal(t, sigStatusVerified, rep.SignatureStatus)
	assert.Equal(t, sigAlgorithmEd25519, rep.SignatureAlgorithm)
	// Must never leak private key material
	assert.NotContains(t, rawJSON, "PRIVATE KEY")
	assert.NotContains(t, rawJSON, hex.EncodeToString(f.signer.PrivateKey))

	// Human table output
	human, err := runBrokerCmd(t, f.projectRoot, "grants", "show", active.ID)
	require.NoError(t, err)
	assert.Contains(t, human, "Capability Grant: "+active.ID)
	assert.Contains(t, human, "Status:       active")
	assert.Contains(t, human, "Constraints:  image_prefix=ghcr.io/zqk/, network_mode=none")
	assert.Contains(t, human, "Signature:    verified (ed25519, verified=true)")

	// YAML format parity
	yamlOut, err := runBrokerCmd(t, f.projectRoot, "grants", "show", active.ID, "--format", "yaml")
	require.NoError(t, err)
	var yamlRep GrantShowReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlRep), yamlOut)
	assert.Equal(t, active.ID, yamlRep.ID)
	assert.True(t, yamlRep.SignatureVerified)
	assert.Equal(t, sigStatusVerified, yamlRep.SignatureStatus)

	// Revoked, expired, consumed lifecycle statuses
	revRep, _, err := runGrantsShowJSON(t, f.projectRoot, revoked.ID)
	require.NoError(t, err)
	assert.Equal(t, "revoked", revRep.Status)
	assert.True(t, revRep.SignatureVerified)

	expRep, _, err := runGrantsShowJSON(t, f.projectRoot, expired.ID)
	require.NoError(t, err)
	assert.Equal(t, "expired", expRep.Status)
	assert.NotNil(t, expRep.ExpiresAt)
	assert.True(t, expRep.SignatureVerified)

	consRep, _, err := runGrantsShowJSON(t, f.projectRoot, consumed.ID)
	require.NoError(t, err)
	assert.Equal(t, "consumed", consRep.Status)
	assert.True(t, consRep.SignatureVerified)
}

func TestBrokerGrantsShow_NoTrustedKeysAndExplicitTrustedKeyFlag(t *testing.T) {
	f := newGrantFixture(t)
	g := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-seat-1",
		Lifetime:   guard.LifetimeOnce,
	})

	// Without any trusted_keys directory or --trusted-key flag, reports unverified_no_trusted_keys
	rep, _, err := runGrantsShowJSON(t, f.projectRoot, g.ID)
	require.NoError(t, err)
	assert.False(t, rep.SignatureVerified)
	assert.Equal(t, sigStatusUnverifiedNoKeys, rep.SignatureStatus)

	// Passing --trusted-key verifies cryptographically
	var pub ed25519.PublicKey
	for _, k := range f.trusted {
		pub = k
	}
	extPub := writeTrustedPubKeyPEM(t, t.TempDir(), "approver.pub", pub)
	verifiedRep, _, err := runGrantsShowJSON(t, f.projectRoot, g.ID, "--trusted-key", extPub)
	require.NoError(t, err)
	assert.True(t, verifiedRep.SignatureVerified)
	assert.Equal(t, sigStatusVerified, verifiedRep.SignatureStatus)
}

func TestBrokerGrantsShow_FailClosedBoundaries(t *testing.T) {
	f := newGrantFixture(t)
	g := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-seat-1",
		Lifetime:   guard.LifetimeStanding,
		Reason:     "original reason",
	})

	var pub ed25519.PublicKey
	for _, k := range f.trusted {
		pub = k
	}
	trustedDir := filepath.Join(guard.GuardDir(f.projectRoot), serveTrustedKeysDirName)
	writeTrustedPubKeyPEM(t, trustedDir, "approver.pub", pub)

	cases := []struct {
		name      string
		args      []string
		wantError string
	}{
		{"blank id", []string{"grants", "show", "   "}, "grant id is required"},
		{"write grant id rejected", []string{"grants", "show", "GRT-123-abcd"}, "protected-path write grant"},
		{"malformed id", []string{"grants", "show", "bogus-1"}, "invalid capability grant id"},
		{"unknown grant id", []string{"grants", "show", "CGR-0-deadbeef"}, "not found"},
		{"missing arg", []string{"grants", "show"}, "accepts 1 arg"},
		{"extra arg", []string{"grants", "show", g.ID, "CGR-2"}, "accepts 1 arg"},
		{"unsupported format", []string{"grants", "show", g.ID, "--format", "xml"}, "unsupported output format"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runBrokerCmd(t, f.projectRoot, tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}

	t.Run("tampered grant payload fails closed", func(t *testing.T) {
		grantPath := filepath.Join(guard.CapabilityGrantsDir(f.projectRoot), g.ID+".json")
		raw, err := fileutil.ReadFile(grantPath)
		require.NoError(t, err)
		tampered := strings.Replace(string(raw), "original reason", "tampered reason", 1)
		require.NoError(t, fileutil.WriteFile(grantPath, []byte(tampered), 0o600))

		_, err = runBrokerCmd(t, f.projectRoot, "grants", "show", g.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ed25519 signature verification failed")
	})

	t.Run("corrupt signature hex fails closed even without trusted keys", func(t *testing.T) {
		f2 := newGrantFixture(t)
		g2 := f2.issue(t, guard.IssueCapabilityGrantRequest{
			Capability: "container.build",
			Principal:  "agent-seat-1",
			Lifetime:   guard.LifetimeStanding,
		})
		grantPath := filepath.Join(guard.CapabilityGrantsDir(f2.projectRoot), g2.ID+".json")
		raw, err := fileutil.ReadFile(grantPath)
		require.NoError(t, err)
		corruptSig := strings.Replace(string(raw), g2.Signature, "not-valid-hex!!!", 1)
		require.NoError(t, fileutil.WriteFile(grantPath, []byte(corruptSig), 0o600))

		_, err = runBrokerCmd(t, f2.projectRoot, "grants", "show", g2.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "corrupt signature hex")
	})

	t.Run("corrupt grant json file fails closed", func(t *testing.T) {
		f3 := newGrantFixture(t)
		g3 := f3.issue(t, guard.IssueCapabilityGrantRequest{
			Capability: "container.build",
			Principal:  "agent-seat-1",
			Lifetime:   guard.LifetimeStanding,
		})
		grantPath := filepath.Join(guard.CapabilityGrantsDir(f3.projectRoot), g3.ID+".json")
		require.NoError(t, fileutil.WriteFile(grantPath, []byte("{corrupt json"), 0o600))

		_, err := runBrokerCmd(t, f3.projectRoot, "grants", "show", g3.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "load capability grants")
	})
}

func TestBrokerGrantsShow_ConcurrentRaceSafe(t *testing.T) {
	f := newGrantFixture(t)
	var pub ed25519.PublicKey
	for _, k := range f.trusted {
		pub = k
	}
	trustedDir := filepath.Join(guard.GuardDir(f.projectRoot), serveTrustedKeysDirName)
	writeTrustedPubKeyPEM(t, trustedDir, "approver.pub", pub)

	g := f.issue(t, guard.IssueCapabilityGrantRequest{
		Capability: "container.build",
		Principal:  "agent-seat-1",
		Lifetime:   guard.LifetimeStanding,
	})

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("broker_grants_show_test", "concurrent_show").StartSimple(func() {
			defer wg.Done()
			rep, err := InspectCapabilityGrant(f.projectRoot, g.ID, nil, time.Now().UTC())
			if err != nil {
				errs <- err
				return
			}
			if !rep.SignatureVerified || rep.ID != g.ID {
				errs <- assert.AnError
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func TestBrokerGrantsShow_ASTAuditClean(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, filename := range []string{"grants.go", "grants_show.go"} {
		violations, err := auditor.AuditFile(filename)
		require.NoError(t, err)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("%s prohibited violation [%s] %s at line %d: %s",
					filename, v.Severity, v.Type, v.Pos.Line, v.Message)
			}
		}
		raw, readErr := fileutil.ReadFile(filename)
		require.NoError(t, readErr)
		assert.NotContains(t, strings.ToLower(string(raw)), "'zqk broker'",
			"%s must use paths.CLIUsage instead of hardcoded CLI executable literals", filename)
	}
}
