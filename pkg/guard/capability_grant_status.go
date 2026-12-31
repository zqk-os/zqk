package guard

import "time"

// CapabilityGrantStatus is the computed lifecycle state of a signed capability grant.
type CapabilityGrantStatus string

const (
	// CapabilityStatusActive means the grant can currently authorize requests.
	CapabilityStatusActive CapabilityGrantStatus = "active"
	// CapabilityStatusRevoked means the grant appears in the revocation ledger.
	CapabilityStatusRevoked CapabilityGrantStatus = "revoked"
	// CapabilityStatusConsumed means a single-use grant has already been used.
	CapabilityStatusConsumed CapabilityGrantStatus = "consumed"
	// CapabilityStatusExpired means the grant's expiry has passed.
	CapabilityStatusExpired CapabilityGrantStatus = "expired"
	// CapabilityStatusInvalid means signature, key trust, or kernel scope verification failed.
	CapabilityStatusInvalid CapabilityGrantStatus = "invalid"
)

// CapabilityGrantStatusOf computes the lifecycle status of g as of now. Precedence is
// revoked, consumed (single-use only), expired, then active. A nil grant is reported
// as revoked so callers fail closed.
func (s *CapabilityGrantStore) CapabilityGrantStatusOf(g *CapabilityGrant, now time.Time) CapabilityGrantStatus {
	if g == nil || s.IsRevoked(g.ID) {
		return CapabilityStatusRevoked
	}
	if g.Lifetime == LifetimeOnce && s.IsConsumed(g.ID) {
		return CapabilityStatusConsumed
	}
	if g.ExpiresAt != nil && !g.ExpiresAt.IsZero() && !now.UTC().Before(g.ExpiresAt.UTC()) {
		return CapabilityStatusExpired
	}
	return CapabilityStatusActive
}
