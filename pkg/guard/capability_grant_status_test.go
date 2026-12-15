package guard

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityGrantStatusOf(t *testing.T) {
	root := t.TempDir()
	store, err := NewCapabilityGrantStore(root, nil)
	require.NoError(t, err)

	now := time.Now().UTC()
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)

	store.mu.Lock()
	store.revocations["CGR-revoked"] = CapabilityRevocation{GrantID: "CGR-revoked"}
	store.consumptions["CGR-once-used"] = CapabilityConsumption{GrantID: "CGR-once-used"}
	store.consumptions["CGR-standing-marked"] = CapabilityConsumption{GrantID: "CGR-standing-marked"}
	store.mu.Unlock()

	tests := []struct {
		name  string
		grant *CapabilityGrant
		want  CapabilityGrantStatus
	}{
		{"nil fails closed as revoked", nil, CapabilityStatusRevoked},
		{"revoked wins over expiry", &CapabilityGrant{ID: "CGR-revoked", Lifetime: LifetimeUntil, ExpiresAt: &past}, CapabilityStatusRevoked},
		{"consumed once grant", &CapabilityGrant{ID: "CGR-once-used", Lifetime: LifetimeOnce}, CapabilityStatusConsumed},
		{"consumption ledger ignored for non-once", &CapabilityGrant{ID: "CGR-standing-marked", Lifetime: LifetimeStanding}, CapabilityStatusActive},
		{"expired", &CapabilityGrant{ID: "CGR-e", Lifetime: LifetimeUntil, ExpiresAt: &past}, CapabilityStatusExpired},
		{"expiry boundary is expired", &CapabilityGrant{ID: "CGR-b", Lifetime: LifetimeUntil, ExpiresAt: &now}, CapabilityStatusExpired},
		{"not yet expired", &CapabilityGrant{ID: "CGR-f", Lifetime: LifetimeUntil, ExpiresAt: &future}, CapabilityStatusActive},
		{"standing active", &CapabilityGrant{ID: "CGR-s", Lifetime: LifetimeStanding}, CapabilityStatusActive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, store.CapabilityGrantStatusOf(tc.grant, now))
		})
	}
}
