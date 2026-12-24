package entitlements

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadLicense_WhitespaceEnvDoesNotBypassCommunity(t *testing.T) {
	priorChecker := CurrentCheckerForTest()
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
	})

	t.Setenv("HOME", t.TempDir())
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "   \t\n  ")
	RegisterChecker(&CommunityChecker{})

	LoadLicense()

	if err := CheckEvolveEntitlement(context.Background(), 4); err == nil {
		t.Fatal("expected whitespace-only license key env var NOT to unlock enterprise tier")
	}
}

func TestLoadLicense_TrimsTrailingNewlineInLicenseFile(t *testing.T) {
	priorChecker := CurrentCheckerForTest()
	priorKey := DefaultPublicKeyHex
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
		DefaultPublicKeyHex = priorKey
	})

	pub, priv := generateEntitlementTestKeys(t)
	DefaultPublicKeyHex = hex.EncodeToString(pub)

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "")

	stateDir := filepath.Join(tmpHome, paths.ProjectStateDir)
	if err := fileutil.EnsureDir(stateDir); err != nil {
		t.Fatalf("EnsureDir failed: %v", err)
	}
	signed := createSignedLicenseToken(t, priv, []string{"mesh"}, time.Now().Add(time.Hour))
	licensePath := filepath.Join(stateDir, "license.jwt")
	if err := fileutil.WriteFile(licensePath, []byte("  "+signed+"\n"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	RegisterChecker(&CommunityChecker{})
	LoadLicense()

	if err := CheckMeshEntitlement(context.Background()); err != nil {
		t.Fatalf("expected newline-terminated license.jwt to verify cleanly, got: %v", err)
	}
}

func TestCurrentChecker_NilFallsBackToCommunity(t *testing.T) {
	priorChecker := CurrentCheckerForTest()
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
	})

	setGlobalChecker(nil)

	if err := CheckEvolveEntitlement(context.Background(), 4); err == nil {
		t.Fatal("expected nil globalChecker fallback to enforce community limit")
	}
}

func TestGlobalChecker_ConcurrentRegisterAndChecksRaceFree(t *testing.T) {
	priorChecker := CurrentCheckerForTest()
	t.Cleanup(func() {
		RegisterChecker(priorChecker)
	})

	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		goroutinelabels.StartNamedGoroutine("entitlements-test", "concurrent-check", func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if j%2 == 0 {
					RegisterChecker(&CommunityChecker{})
				} else {
					RegisterChecker(&EnterpriseChecker{})
				}
				if c := CurrentCheckerForTest(); c == nil {
					t.Errorf("expected non-nil active checker")
				}
				if err := CheckEvolveEntitlement(ctx, 2); err != nil {
					t.Errorf("limit 2 must always be allowed: %v", err)
				}
				if err := CheckMeshEntitlement(ctx); err != nil && err.Error() == "" {
					t.Errorf("expected non-empty mesh entitlement error")
				}
				if err := CheckEntitlementBundle(ctx, BundleElevatedObject); err != nil && err.Error() == "" {
					t.Errorf("expected non-empty bundle entitlement error")
				}
			}
		})
	}
	wg.Wait()
}
