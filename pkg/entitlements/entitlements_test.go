package entitlements

import (
	"context"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
)

func TestCommunityChecker(t *testing.T) {
	checker := &CommunityChecker{}
	ctx := context.Background()

	// Limit <= 3 should pass
	if err := checker.CheckEvolveLimit(ctx, 3); err != nil {
		t.Errorf("expected no error for limit 3, got: %v", err)
	}

	// Limit > 3 should fail
	err := checker.CheckEvolveLimit(ctx, 4)
	if err == nil {
		t.Error("expected error for limit 4, got nil")
	} else if !strings.Contains(err.Error(), "community tier is limited to 3") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestEnterpriseChecker(t *testing.T) {
	checker := &EnterpriseChecker{}
	ctx := context.Background()

	// Any limit should pass
	if err := checker.CheckEvolveLimit(ctx, 100); err != nil {
		t.Errorf("expected no error for limit 100, got: %v", err)
	}
}

type mockChecker struct {
	called bool
}

func (m *mockChecker) CheckEvolveLimit(ctx context.Context, limit int) error {
	m.called = true
	return nil
}

func (m *mockChecker) CheckMeshEntitlement(ctx context.Context) error {
	return nil
}

func (m *mockChecker) CheckBundle(ctx context.Context, bundle string) error {
	return nil
}

func TestRegisterChecker(t *testing.T) {
	// Reset global state
	defer func() {
		globalChecker = &CommunityChecker{}
	}()

	mock := &mockChecker{}
	RegisterChecker(mock)

	ctx := context.Background()
	if err := CheckEvolveEntitlement(ctx, 10); err != nil {
		t.Fatalf("expected mock checker to allow limit 10, got: %v", err)
	}

	if !mock.called {
		t.Error("expected mock checker to be called")
	}
}

func TestCheckEvolveEntitlement_RejectsUnverifiedKey(t *testing.T) {
	// Reset global state
	defer func() {
		globalChecker = &CommunityChecker{}
	}()

	ctx := context.Background()

	// Without key, should fail limit > 3
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "")
	globalChecker = &CommunityChecker{}
	if err := CheckEvolveEntitlement(ctx, 4); err == nil {
		t.Error("expected error without license key for limit 4")
	}

	// An unverified key must stay on the community tier.
	t.Setenv(brand.DefaultEnvPrefix+"_LICENSE_KEY", "mock-enterprise-key")
	LoadLicense()
	if err := CheckEvolveEntitlement(ctx, 4); err == nil {
		t.Error("expected unverified license key to remain limited to the community tier")
	}
	if _, ok := CurrentCheckerForTest().(*CommunityChecker); !ok {
		t.Errorf("expected CommunityChecker for an unverified key, got %T", CurrentCheckerForTest())
	}
}
