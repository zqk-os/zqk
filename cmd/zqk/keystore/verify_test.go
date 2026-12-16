package keystore

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

type ed25519Fixture struct {
	pub       ed25519.PublicKey
	priv      ed25519.PrivateKey
	pkcs8PEM  []byte
	pkixPEM   []byte
	privHex   string
	seedHex   string
	pubHex    string
	secretSub string
}

func newEd25519Fixture(t *testing.T) ed25519Fixture {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	pkcs8PEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8DER})

	pkixDER, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	pkixPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkixDER})

	pemLines := strings.Split(strings.TrimSpace(string(pkcs8PEM)), "\n")
	require.GreaterOrEqual(t, len(pemLines), 3)

	return ed25519Fixture{
		pub:       pub,
		priv:      priv,
		pkcs8PEM:  pkcs8PEM,
		pkixPEM:   pkixPEM,
		privHex:   hex.EncodeToString(priv),
		seedHex:   hex.EncodeToString(priv.Seed()),
		pubHex:    hex.EncodeToString(pub),
		secretSub: pemLines[1],
	}
}

func assertNoSecretLeak(t *testing.T, fixture ed25519Fixture, outputs ...string) {
	t.Helper()
	for _, out := range outputs {
		assert.NotContains(t, out, fixture.privHex, "output must never leak full private key hex")
		assert.NotContains(t, out, fixture.seedHex, "output must never leak private seed hex")
		assert.NotContains(t, out, fixture.secretSub, "output must never leak PKCS8 PEM body")
		privatePEMMarker := "BEGIN " + "PRIVATE KEY"
		assert.NotContains(t, out, privatePEMMarker, "output must never leak private PEM header")
	}
}

func executeKeystoreVerify(t *testing.T, projectRoot string, args ...string) (string, string, error) {
	t.Helper()
	outPath := filepath.Join(projectRoot, "verify_output.txt")
	_ = fileutil.Remove(outPath)
	cmd := NewKeystoreCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	fullArgs := append([]string{"verify", "--output", outPath}, args...)
	cmd.SetArgs(fullArgs)
	err := cmd.Execute()
	outBytes, readErr := fileutil.ReadFile(outPath)
	if readErr == nil && len(outBytes) > 0 {
		return string(outBytes), stderr.String(), err
	}
	return stdout.String(), stderr.String(), err
}

func TestKeystoreVerify_AllPrivateAndPublicFormats(t *testing.T) {
	t.Parallel()

	fix := newEd25519Fixture(t)
	projectRoot := t.TempDir()
	extDir := t.TempDir()

	privCases := []struct {
		name string
		data []byte
	}{
		{name: "pkcs8_pem", data: fix.pkcs8PEM},
		{name: "hex_128_key", data: []byte(fix.privHex + "\n")},
		{name: "hex_64_seed", data: []byte(fix.seedHex + "\n")},
		{name: "raw_64_bytes", data: []byte(fix.priv)},
	}

	pubCases := []struct {
		name string
		data []byte
	}{
		{name: "pkix_pem", data: fix.pkixPEM},
		{name: "hex_64_pub", data: []byte(fix.pubHex + "\n")},
		{name: "raw_32_pub", data: []byte(fix.pub)},
	}

	for _, pc := range privCases {
		pc := pc
		privPath := filepath.Join(extDir, pc.name+".key")
		require.NoError(t, fileutil.WriteFile(privPath, pc.data, paths.FilePerm600))
		if runtime.GOOS != "windows" {
			require.NoError(t, fileutil.Chmod(privPath, paths.FilePerm600))
		}

		for _, pubC := range pubCases {
			pubC := pubC
			t.Run(pc.name+"_with_"+pubC.name, func(t *testing.T) {
				t.Parallel()
				pubPath := filepath.Join(projectRoot, pc.name+"_"+pubC.name+".pub")
				require.NoError(t, fileutil.WriteFile(pubPath, pubC.data, paths.FilePerm644))

				report, err := verifyEd25519Keystore(VerifyKeystoreOptions{
					KeyPath:       privPath,
					PublicKeyPath: pubPath,
					ProjectRoot:   projectRoot,
				})
				require.NoError(t, err)
				assert.True(t, report.Verified)
				assert.Equal(t, verifyAlgorithmEd25519, report.Algorithm)
				assert.Equal(t, formatPublicKeyFingerprint(fix.pub), report.Fingerprint)
				assert.Equal(t, fix.pubHex, report.PublicKeyHex)
				assert.Equal(t, containmentStatusExternal, report.ContainmentStatus)
				assert.Equal(t, keypairMatchMatched, report.KeypairMatch)
				assert.Empty(t, report.Remediations)
				if runtime.GOOS != "windows" {
					assert.Equal(t, "0600", report.Permissions)
				}
			})
		}
	}
}

func TestKeystoreVerifyCLI_OutputFormatParityAndZeroLeak(t *testing.T) {
	fix := newEd25519Fixture(t)
	projectRoot := t.TempDir()
	extDir := t.TempDir()

	privPath := filepath.Join(extDir, "approver.key")
	pubPath := filepath.Join(projectRoot, "approver.pub")
	require.NoError(t, fileutil.WriteFile(privPath, fix.pkcs8PEM, paths.FilePerm600))
	if runtime.GOOS != "windows" {
		require.NoError(t, fileutil.Chmod(privPath, paths.FilePerm600))
	}
	require.NoError(t, fileutil.WriteFile(pubPath, fix.pkixPEM, paths.FilePerm644))

	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)
	t.Setenv("ZQK_APPROVER_KEY", privPath)

	// 1. Table format (default), resolving key from ZQK_APPROVER_KEY
	tableOut, tableErr, err := executeKeystoreVerify(t, projectRoot, "--pub", pubPath)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Keystore Ed25519 Verification: PASS")
	assert.Contains(t, tableOut, formatPublicKeyFingerprint(fix.pub))
	assert.Contains(t, tableOut, "Containment: external")
	assert.Contains(t, tableOut, "Keypair:     matched")
	assertNoSecretLeak(t, fix, tableOut, tableErr)

	// 2. JSON format
	jsonOut, jsonErr, err := executeKeystoreVerify(t, projectRoot, "--key", privPath, "--pub", pubPath, "--format", "json")
	require.NoError(t, err)
	var jsonReport KeystoreVerifyReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonReport))
	assert.True(t, jsonReport.Verified)
	assert.Equal(t, formatPublicKeyFingerprint(fix.pub), jsonReport.Fingerprint)
	assert.Equal(t, containmentStatusExternal, jsonReport.ContainmentStatus)
	assert.Equal(t, keypairMatchMatched, jsonReport.KeypairMatch)
	assertNoSecretLeak(t, fix, jsonOut, jsonErr)

	// 3. YAML format
	yamlOut, yamlErr, err := executeKeystoreVerify(t, projectRoot, "--key", privPath, "--pub", pubPath, "--format", "yaml")
	require.NoError(t, err)
	var yamlReport KeystoreVerifyReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.True(t, yamlReport.Verified)
	assert.Equal(t, formatPublicKeyFingerprint(fix.pub), yamlReport.Fingerprint)
	assert.Equal(t, containmentStatusExternal, yamlReport.ContainmentStatus)
	assert.Equal(t, keypairMatchMatched, yamlReport.KeypairMatch)
	assertNoSecretLeak(t, fix, yamlOut, yamlErr)
}

func TestKeystoreVerifyCLI_NegativeBoundaries_FailClosedAndZeroLeak(t *testing.T) {
	fix := newEd25519Fixture(t)
	otherFix := newEd25519Fixture(t)
	projectRoot := t.TempDir()
	extDir := t.TempDir()

	t.Setenv("ZQK_PROJECT_ROOT", projectRoot)
	t.Setenv("ZQK_APPROVER_KEY", "")
	t.Setenv("ZQK_TRAY_SIGNING_KEY", "")

	t.Run("missing_key_fails_closed", func(t *testing.T) {
		_, _, err := executeKeystoreVerify(t, projectRoot, "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ed25519 private key path is required")
	})

	t.Run("world_readable_key_fails_closed", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX permission bits not enforced on Windows")
		}
		keyPath := filepath.Join(extDir, "world_readable.key")
		require.NoError(t, fileutil.WriteFile(keyPath, fix.pkcs8PEM, paths.FilePerm644))
		require.NoError(t, fileutil.Chmod(keyPath, paths.FilePerm644))

		stdout, stderr, err := executeKeystoreVerify(t, projectRoot, "--key", keyPath, "--format", "json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "keystore verification failed")

		var report KeystoreVerifyReport
		require.NoError(t, json.Unmarshal([]byte(stdout), &report))
		assert.False(t, report.Verified)
		assert.Equal(t, "0644", report.Permissions)
		assert.NotEmpty(t, report.Remediations)
		assert.Contains(t, strings.Join(report.Remediations, " "), "chmod 0600")
		assertNoSecretLeak(t, fix, stdout, stderr, err.Error())
	})

	t.Run("in_project_private_key_fails_closed", func(t *testing.T) {
		inProjDir := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore")
		require.NoError(t, fileutil.MkdirAll(inProjDir, paths.DirPerm700))
		inProjKey := filepath.Join(inProjDir, "auditor.priv")
		require.NoError(t, fileutil.WriteFile(inProjKey, fix.pkcs8PEM, paths.FilePerm600))
		if runtime.GOOS != "windows" {
			require.NoError(t, fileutil.Chmod(inProjKey, paths.FilePerm600))
		}

		stdout, stderr, err := executeKeystoreVerify(t, projectRoot, "--key", inProjKey, "--format", "yaml")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "keystore verification failed")

		var report KeystoreVerifyReport
		require.NoError(t, yaml.Unmarshal([]byte(stdout), &report))
		assert.False(t, report.Verified)
		assert.Equal(t, containmentStatusInProject, report.ContainmentStatus)
		assert.NotEmpty(t, report.Remediations)
		assert.Contains(t, strings.Join(report.Remediations, " "), "Move private key outside project root")
		assertNoSecretLeak(t, fix, stdout, stderr, err.Error())
	})

	t.Run("mismatched_public_private_pair_fails_closed", func(t *testing.T) {
		keyPath := filepath.Join(extDir, "mismatch.key")
		wrongPubPath := filepath.Join(projectRoot, "wrong.pub")
		require.NoError(t, fileutil.WriteFile(keyPath, []byte(fix.privHex), paths.FilePerm600))
		if runtime.GOOS != "windows" {
			require.NoError(t, fileutil.Chmod(keyPath, paths.FilePerm600))
		}
		require.NoError(t, fileutil.WriteFile(wrongPubPath, otherFix.pkixPEM, paths.FilePerm644))

		stdout, stderr, err := executeKeystoreVerify(t, projectRoot, "--key", keyPath, "--pub", wrongPubPath, "--format", "json")
		require.Error(t, err)

		var report KeystoreVerifyReport
		require.NoError(t, json.Unmarshal([]byte(stdout), &report))
		assert.False(t, report.Verified)
		assert.Equal(t, keypairMatchMismatched, report.KeypairMatch)
		assert.NotEmpty(t, report.Remediations)
		assertNoSecretLeak(t, fix, stdout, stderr, err.Error())
	})

	t.Run("corrupt_key_bytes_fail_closed", func(t *testing.T) {
		corruptPath := filepath.Join(extDir, "corrupt.key")
		require.NoError(t, fileutil.WriteFile(corruptPath, []byte("not-a-valid-ed25519-key"), paths.FilePerm600))
		if runtime.GOOS != "windows" {
			require.NoError(t, fileutil.Chmod(corruptPath, paths.FilePerm600))
		}

		stdout, stderr, err := executeKeystoreVerify(t, projectRoot, "--key", corruptPath)
		require.Error(t, err)
		assert.Contains(t, stdout, "Keystore Ed25519 Verification: FAIL")
		assert.Contains(t, stdout, "[FAIL] private_key_integrity")
		assert.Contains(t, stdout, "remediation:")
		assert.NotContains(t, stdout, "not-a-valid-ed25519-key")
		assert.NotContains(t, stderr, "not-a-valid-ed25519-key")
	})

	t.Run("non_ed25519_public_key_fails_closed", func(t *testing.T) {
		ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		ecPubDER, err := x509.MarshalPKIXPublicKey(&ecPriv.PublicKey)
		require.NoError(t, err)
		ecPubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: ecPubDER})

		keyPath := filepath.Join(extDir, "valid_for_ec_pub.key")
		ecPubPath := filepath.Join(projectRoot, "ecdsa.pub")
		require.NoError(t, fileutil.WriteFile(keyPath, fix.pkcs8PEM, paths.FilePerm600))
		if runtime.GOOS != "windows" {
			require.NoError(t, fileutil.Chmod(keyPath, paths.FilePerm600))
		}
		require.NoError(t, fileutil.WriteFile(ecPubPath, ecPubPEM, paths.FilePerm644))

		stdout, stderr, err := executeKeystoreVerify(t, projectRoot, "--key", keyPath, "--pub", ecPubPath, "--format", "json")
		require.Error(t, err)

		var report KeystoreVerifyReport
		require.NoError(t, json.Unmarshal([]byte(stdout), &report))
		assert.False(t, report.Verified)
		assert.Equal(t, keypairMatchInvalidPub, report.KeypairMatch)
		assertNoSecretLeak(t, fix, stdout, stderr, err.Error())
	})
}
