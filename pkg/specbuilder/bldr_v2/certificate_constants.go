package bldr_v2

// Field name constants for certificate objects
// These constants are generated from fields defined in THIS spec (not inherited)
// Inherited fields from base_object are defined in base_object_constants.go (same package)
// All constants are in package bldr_v2, so you can access inherited fields via bldr_v2.FieldX
const (
	// FieldCredentialType is the field name for credential_type
	FieldCredentialType = "credential_type" //nolint:gosec // G101: generated schema field name constant, not a credential value
	// FieldExpiresAt is the field name for expires_at
	FieldExpiresAt = "expires_at"
	// FieldHolderRef is the field name for holder_ref
	FieldHolderRef = "holder_ref"
	// FieldIssuedAt is the field name for issued_at
	FieldIssuedAt = "issued_at"
	// FieldIssuerId is the field name for issuer_id
	FieldIssuerId = "issuer_id"
	// FieldPayload is the field name for payload
	FieldPayload = "payload"
	// CertificateFieldScope is the field name for scope
	CertificateFieldScope = "scope"
)
