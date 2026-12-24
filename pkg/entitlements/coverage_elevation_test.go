package entitlements

import (
	"crypto/ed25519"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/license"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func resetGlobalCheckerForTest(t *testing.T) {
	t.Helper()
	priorChecker := CurrentCheckerForTest()
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
	})
	RegisterChecker(&CommunityChecker{})
}

func setupLicenseTestEnv(t *testing.T, withHome bool) string {
	t.Helper()
	priorChecker := CurrentCheckerForTest()
	priorKey := DefaultPublicKeyHex
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
		DefaultPublicKeyHex = priorKey
	})
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "")
	home := ""
	if withHome {
		home = t.TempDir()
	}
	t.Setenv("HOME", home)
	RegisterChecker(&CommunityChecker{})
	return home
}

func writeLicenseJWT(t *testing.T, dir, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create license dir %s: %v", dir, err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "license.jwt"), []byte(content), paths.FilePerm600); err != nil {
		t.Fatalf("failed to write license file: %v", err)
	}
}

func assertEnterpriseFeaturesLoaded(t *testing.T, want []string) {
	t.Helper()
	activeChecker := CurrentCheckerForTest()
	entChecker, ok := activeChecker.(*EnterpriseChecker)
	if !ok {
		t.Fatalf("expected EnterpriseChecker after loading valid cryptographic license, got %T", activeChecker)
	}
	if len(entChecker.Features) != len(want) {
		t.Fatalf("unexpected features loaded in EnterpriseChecker: got %v, want %v", entChecker.Features, want)
	}
	for i, w := range want {
		if entChecker.Features[i] != w {
			t.Fatalf("unexpected feature[%d]: got %q, want %q", i, entChecker.Features[i], w)
		}
	}
}

func assertCommunityCheckerActive(t *testing.T, reason string) {
	t.Helper()
	if _, ok := CurrentCheckerForTest().(*CommunityChecker); !ok {
		t.Fatalf("expected CommunityChecker (%s), got %T", reason, CurrentCheckerForTest())
	}
}

func generateEntitlementTestKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("failed to generate ed25519 keys: %v", err)
	}
	return pub, priv
}

func createSignedLicenseToken(t *testing.T, priv ed25519.PrivateKey, features []string, exp time.Time) string {
	claims := license.Claims{
		Features: features,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(exp),
			Issuer:    "zqk-billing",
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	signed, err := token.SignedString(priv)
	if err != nil {
		t.Fatalf("failed to sign token: %v", err)
	}
	return signed
}

func TestEntitlementTiersAndConstants(t *testing.T) {
	if TierCommunity != "community" {
		t.Errorf("expected TierCommunity to be 'community', got %s", TierCommunity)
	}
	if TierEnterprise != "enterprise" {
		t.Errorf("expected TierEnterprise to be 'enterprise', got %s", TierEnterprise)
	}
	if BundleElevatedObject != "elevated_object" {
		t.Errorf("expected BundleElevatedObject to be 'elevated_object', got %s", BundleElevatedObject)
	}
}

func setupSignedLicenseTestEnv(t *testing.T) (string, ed25519.PrivateKey) {
	t.Helper()
	home := setupLicenseTestEnv(t, true)
	pub, priv := generateEntitlementTestKeys(t)
	DefaultPublicKeyHex = hex.EncodeToString(pub)
	return home, priv
}

func TestLoadLicense_ValidCryptoToken_StateDir(t *testing.T) {
	home, priv := setupSignedLicenseTestEnv(t)
	tokenStr := createSignedLicenseToken(t, priv, []string{"mesh", "unbounded_evolve"}, time.Now().Add(24*time.Hour))
	writeLicenseJWT(t, filepath.Join(home, paths.ProjectStateDir), tokenStr)

	LoadLicense()
	assertEnterpriseFeaturesLoaded(t, []string{"mesh", "unbounded_evolve"})
}

func TestLoadLicense_ValidCryptoToken_FallbackDataDir(t *testing.T) {
	home, priv := setupSignedLicenseTestEnv(t)
	// Do NOT create license in ProjectStateDir; create only in ProjectDataDir (~/.zqk/license.jwt)
	tokenStr := createSignedLicenseToken(t, priv, []string{"enterprise_all"}, time.Now().Add(12*time.Hour))
	writeLicenseJWT(t, filepath.Join(home, paths.ProjectDataDir), tokenStr)

	LoadLicense()
	assertEnterpriseFeaturesLoaded(t, []string{"enterprise_all"})
}

func TestLoadLicense_InvalidHexPublicKey(t *testing.T) {
	home := setupLicenseTestEnv(t, true)
	writeLicenseJWT(t, filepath.Join(home, paths.ProjectStateDir), "some-jwt-token")

	// Corrupt the public key hex string
	DefaultPublicKeyHex = "not-a-valid-hex-key"

	LoadLicense()
	// Should safely return without upgrading
	assertCommunityCheckerActive(t, "invalid pubkey hex")
}

func TestLoadLicense_NoLicenseFiles(t *testing.T) {
	setupLicenseTestEnv(t, true)

	LoadLicense()
	assertCommunityCheckerActive(t, "no license files exist")
}

func TestLoadLicense_UserHomeDirError(t *testing.T) {
	setupLicenseTestEnv(t, false)

	LoadLicense()
	assertCommunityCheckerActive(t, "HOME is empty")
}
