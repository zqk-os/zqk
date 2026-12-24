// BLI-STARTER-COMMUNITY-026 / PRI-STARTER-COMMUNITY-026 coverage elevation
package entitlements

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
)

func TestCommunityChecker_MeshAndUnknownBundle(t *testing.T) {
	t.Parallel()
	c := &CommunityChecker{}
	ctx := context.Background()

	if err := c.CheckMeshEntitlement(ctx); err == nil || !strings.Contains(err.Error(), "Enterprise") {
		t.Fatalf("mesh should refuse: %v", err)
	}
	if err := c.CheckBundle(ctx, "mesh"); err == nil {
		t.Fatal("bundle mesh should refuse")
	}
	if err := c.CheckBundle(ctx, "unknown-pack"); err == nil || !strings.Contains(err.Error(), "unknown-pack") {
		t.Fatalf("unknown bundle should name itself: %v", err)
	}
}

func TestEnterpriseChecker_MeshAndEvolve(t *testing.T) {
	t.Parallel()
	e := &EnterpriseChecker{Features: []string{"mesh"}}
	ctx := context.Background()
	if err := e.CheckMeshEntitlement(ctx); err != nil {
		t.Fatalf("enterprise mesh: %v", err)
	}
	if err := e.CheckEvolveLimit(ctx, 99); err != nil {
		t.Fatalf("enterprise evolve: %v", err)
	}
	if err := e.CheckBundle(ctx, "anything"); err != nil {
		t.Fatalf("enterprise bundle: %v", err)
	}
}

func TestRegisterChecker_NilKeepsPrior(t *testing.T) {
	resetGlobalCheckerForTest(t)

	RegisterChecker(nil)
	assertCommunityCheckerActive(t, "nil register must keep community checker")
}

func TestCheckWrappers_DelegateToGlobal(t *testing.T) {
	resetGlobalCheckerForTest(t)

	ctx := context.Background()
	if err := CheckMeshEntitlement(ctx); err == nil {
		t.Fatal("community mesh wrapper")
	}
	if err := CheckEntitlementBundle(ctx, BundleElevatedObject); err == nil {
		t.Fatal("community elevated wrapper")
	}

	RegisterChecker(&EnterpriseChecker{})
	if err := CheckMeshEntitlement(ctx); err != nil {
		t.Fatalf("enterprise mesh wrapper: %v", err)
	}
	if err := CheckEntitlementBundle(ctx, BundleElevatedObject); err != nil {
		t.Fatalf("enterprise elevated wrapper: %v", err)
	}
}

func TestLoadLicense_InvalidJWTFileKeepsCommunity(t *testing.T) {
	home := setupLicenseTestEnv(t, true)
	writeLicenseJWT(t, filepath.Join(home, paths.ProjectStateDir), "not-a-jwt")

	LoadLicense()
	assertCommunityCheckerActive(t, "invalid jwt must stay community")
}
