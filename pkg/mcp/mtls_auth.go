package mcp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pki"
)

const (
	mtlsCanonicalAccountPrefix = "ACC-"
	mtlsURISchemeZQK           = "zqk"
	mtlsURISchemeSPIFFE        = "spiffe"
	mtlsURIAccountSegment      = "account"
	mtlsURISessionSegment      = "session"
	mtlsURISeatSegment         = "seat"
)

// SessionVerifier validates whether a Knowledge Kernel session (SES-*) is active
// and not revoked or expired. Returning a non-nil error rejects authentication.
type SessionVerifier interface {
	VerifySession(ctx context.Context, sessionID, accountID string) error
}

// SessionVerifierFunc adapts a function to SessionVerifier.
type SessionVerifierFunc func(ctx context.Context, sessionID, accountID string) error

// VerifySession invokes the adapted function.
func (f SessionVerifierFunc) VerifySession(ctx context.Context, sessionID, accountID string) error {
	return f(ctx, sessionID, accountID)
}

var errNoVerifiedMTLSClientCert = errors.New("no verified mTLS client certificate")

// handleMultiClientAuthenticationFlow enforces cryptographic authentication for TCP/TLS/mTLS sessions.
func (s *Server) handleMultiClientAuthenticationFlow(ctx context.Context, clientID, accountID string, clientInfo map[string]any, initParams InitializeParams) (map[string]any, string, error) {
	if isTrustedLoopbackAdapter(initParams.ClientInfo.Name, clientID) && s.verifyLoopbackAdapterToken(initParams) {
		if accountID != emptyValue && accountID != SystemAccountID {
			return nil, "", &JSONRPCError{
				Code:    Unauthenticated,
				Message: "Authentication required: loopback adapter token cannot assume arbitrary account_id without account credentials",
			}
		}
		accountID = SystemAccountID
		clientInfo[clientInfoAccountID] = accountID
		return clientInfo, accountID, nil
	}

	hasExplicitCreds := hasCredentials(clientInfo) ||
		(initParams.Capabilities != nil && (initParams.Capabilities[clientInfoPassword] != nil ||
			initParams.Capabilities["secret"] != nil ||
			initParams.Capabilities["keystore_secret"] != nil ||
			initParams.Capabilities["api_key"] != nil))
	if hasExplicitCreds {
		authedInfo, resolvedAccountID, authErr := s.handleCredentialAuthentication(ctx, clientInfo, initParams)
		if authErr != nil {
			return nil, "", authErr
		}
		if accountID != emptyValue && accountID != resolvedAccountID {
			return nil, "", &JSONRPCError{
				Code:    Unauthenticated,
				Message: "Authentication failed: supplied account_id does not match authenticated credential",
			}
		}
		return authedInfo, resolvedAccountID, nil
	}

	if authedInfo, resolvedAccountID, handled, authErr := s.authenticateFromVerifiedMTLS(ctx, clientInfo, initParams); handled {
		if authErr != nil {
			return nil, "", authErr
		}
		return authedInfo, resolvedAccountID, nil
	}

	return nil, "", &JSONRPCError{
		Code:    Unauthenticated,
		Message: "Authentication required: loopback/TCP MCP listener requires verified credentials or mTLS (CRIT-CEF-R15-MCP-LOOPBACK-AUTH-001)",
	}
}

// hasVerifiedMTLSClientCert returns true only when TLS handshake completed with at least one
// CA-verified peer certificate chain containing a non-nil leaf certificate.
func hasVerifiedMTLSClientCert(tlsState *tls.ConnectionState) bool {
	return tlsState != nil &&
		tlsState.HandshakeComplete &&
		len(tlsState.VerifiedChains) > 0 &&
		len(tlsState.VerifiedChains[0]) > 0 &&
		tlsState.VerifiedChains[0][0] != nil
}

// extractVerifiedMTLSIdentity extracts a single unambiguous candidate account identity from the
// CA-verified leaf certificate in tlsState.VerifiedChains[0][0].
func extractVerifiedMTLSIdentity(tlsState *tls.ConnectionState) (string, error) {
	if !hasVerifiedMTLSClientCert(tlsState) {
		return emptyValue, errNoVerifiedMTLSClientCert
	}
	return extractIdentityFromCertificate(tlsState.VerifiedChains[0][0])
}

func extractIdentityFromCertificate(leaf *x509.Certificate) (string, error) {
	if leaf == nil {
		return emptyValue, errNoVerifiedMTLSClientCert
	}

	seen := make(map[string]struct{})
	candidates := make([]string, 0, 2)
	addCandidate := func(raw string) {
		val := strings.TrimSpace(raw)
		if val == emptyValue {
			return
		}
		if _, exists := seen[val]; exists {
			return
		}
		seen[val] = struct{}{}
		candidates = append(candidates, val)
	}

	for _, uri := range leaf.URIs {
		id, matched, err := extractAccountFromSANURI(uri)
		if err != nil {
			return emptyValue, err
		}
		if matched {
			addCandidate(id)
		}
	}
	for _, dnsName := range leaf.DNSNames {
		trimmed := strings.TrimSpace(dnsName)
		if isMTLSAccountIDToken(trimmed) {
			addCandidate(trimmed)
		}
	}
	for _, email := range leaf.EmailAddresses {
		trimmed := strings.TrimSpace(email)
		if isMTLSAccountIDToken(trimmed) {
			addCandidate(trimmed)
		}
	}
	addCandidate(leaf.Subject.CommonName)

	if len(candidates) > 1 {
		return emptyValue, errfmt.Errorf("ambiguous mTLS client certificate identity: conflicting SAN/CN claims (%s)", strings.Join(candidates, ", "))
	}
	if len(candidates) == 1 {
		if strings.Contains(candidates[0], "@") {
			if err := verifySingleEmailSAN(candidates[0], leaf.EmailAddresses); err != nil {
				return emptyValue, err
			}
		}
		return candidates[0], nil
	}

	emailCandidate, err := extractUniqueEmailSAN(leaf.EmailAddresses)
	if err != nil {
		return emptyValue, err
	}
	if emailCandidate != emptyValue {
		return emailCandidate, nil
	}
	return emptyValue, errfmt.Errorf("mTLS client certificate contains no usable account identity")
}

func extractAccountFromSANURI(u *url.URL) (string, bool, error) {
	if u == nil {
		return emptyValue, false, nil
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case mtlsURISchemeZQK:
		if !strings.EqualFold(u.Host, mtlsURIAccountSegment) {
			return emptyValue, false, nil
		}
		if u.RawQuery != emptyValue || u.Fragment != emptyValue {
			return emptyValue, false, errfmt.Errorf("malformed zqk account SAN URI %q", u.String())
		}
		id := strings.TrimPrefix(u.Path, "/")
		if id == emptyValue || strings.ContainsAny(id, "/ \t\r\n") {
			return emptyValue, false, errfmt.Errorf("malformed zqk account SAN URI %q", u.String())
		}
		return id, true, nil

	case mtlsURISchemeSPIFFE:
		if strings.TrimSpace(u.Host) == emptyValue {
			return emptyValue, false, errfmt.Errorf("malformed spiffe SAN URI %q: missing trust domain", u.String())
		}
		if u.RawQuery != emptyValue || u.Fragment != emptyValue {
			return emptyValue, false, errfmt.Errorf("malformed spiffe SAN URI %q", u.String())
		}
		trimmedPath := strings.TrimPrefix(u.Path, "/")
		if trimmedPath == emptyValue {
			return emptyValue, false, nil
		}
		parts := strings.Split(trimmedPath, "/")
		for i, part := range parts {
			if part != mtlsURIAccountSegment {
				continue
			}
			if i != len(parts)-2 {
				return emptyValue, false, errfmt.Errorf("malformed spiffe account SAN URI %q", u.String())
			}
			id := strings.TrimSpace(parts[i+1])
			if id == emptyValue || strings.ContainsAny(id, " \t\r\n") {
				return emptyValue, false, errfmt.Errorf("malformed spiffe account SAN URI %q", u.String())
			}
			return id, true, nil
		}
		return emptyValue, false, nil

	default:
		return emptyValue, false, nil
	}
}

func isMTLSAccountIDToken(value string) bool {
	if value == emptyValue || strings.ContainsAny(value, " \t\r\n/") {
		return false
	}
	if strings.HasPrefix(value, mtlsCanonicalAccountPrefix) && len(value) > len(mtlsCanonicalAccountPrefix) {
		return true
	}
	if strings.HasPrefix(value, AccountIDPrefix) && len(value) > len(AccountIDPrefix) {
		return true
	}
	return false
}

func extractUniqueEmailSAN(emails []string) (string, error) {
	var unique string
	for _, raw := range emails {
		trimmed := strings.TrimSpace(raw)
		if trimmed == emptyValue {
			continue
		}
		if unique == emptyValue {
			unique = trimmed
			continue
		}
		if !strings.EqualFold(unique, trimmed) {
			return emptyValue, errfmt.Errorf("ambiguous mTLS client certificate identity: multiple email SANs (%s, %s)", unique, trimmed)
		}
	}
	return unique, nil
}

func verifySingleEmailSAN(cnEmail string, emails []string) error {
	for _, raw := range emails {
		trimmed := strings.TrimSpace(raw)
		if trimmed != emptyValue && !strings.EqualFold(trimmed, cnEmail) {
			return errfmt.Errorf("ambiguous mTLS client certificate identity: conflicting email SAN (%s) and CN (%s)", trimmed, cnEmail)
		}
	}
	return nil
}

func (s *Server) resolveVerifiedMTLSAccount(identity, projectRoot string) (string, []string, []string, error) {
	if projectRoot == emptyValue {
		return emptyValue, nil, nil, errfmt.Errorf("project root unavailable for mTLS account verification")
	}
	identity = strings.TrimSpace(identity)
	if identity == emptyValue {
		return emptyValue, nil, nil, errfmt.Errorf("empty mTLS client certificate identity")
	}

	accountObj, err := s.loadAccountObject(identity, projectRoot)
	if err != nil && strings.Contains(identity, "@") {
		accountObj, err = s.loadAccountByEmail(identity, projectRoot)
	}
	if err != nil || accountObj == nil {
		return emptyValue, nil, nil, errfmt.Errorf("mTLS client certificate identity %q is not a registered account", identity)
	}

	if kind := objects.GetString(accountObj, objects.FieldKeyKind); kind != emptyValue && kind != "account" {
		return emptyValue, nil, nil, errfmt.Errorf("mTLS client certificate identity %q does not reference an account object", identity)
	}
	status, ok := accountObj[objects.FieldKeyStatus].(string)
	if !ok || !strings.EqualFold(strings.TrimSpace(status), objects.ObjectStatusActive) {
		return emptyValue, nil, nil, errfmt.Errorf("mTLS account %q is not active", identity)
	}
	if revoked, ok := accountObj[objects.FieldKeyRevoked].(bool); ok && revoked {
		return emptyValue, nil, nil, errfmt.Errorf("mTLS account %q is revoked", identity)
	}

	resolvedID, _ := accountObj[objects.FieldKeyID].(string)
	resolvedID = strings.TrimSpace(resolvedID)
	if resolvedID == emptyValue {
		resolvedID = authcred.CanonicalAccountID(projectRoot, identity)
	}
	if resolvedID == emptyValue {
		return emptyValue, nil, nil, errfmt.Errorf("mTLS account %q missing canonical account id", identity)
	}

	roles, permissions := extractRolesAndPermissions(accountObj)
	return resolvedID, roles, permissions, nil
}

func verifyClaimedAccountMatchesMTLS(projectRoot, verifiedAccountID string, clientInfo map[string]any, initParams InitializeParams) error {
	checkClaim := func(raw any) error {
		if raw == nil {
			return nil
		}
		claimed, ok := raw.(string)
		if !ok {
			return &JSONRPCError{
				Code:    Unauthenticated,
				Message: "Authentication failed: supplied account_id has invalid type for mTLS session",
			}
		}
		claimed = strings.TrimSpace(claimed)
		if claimed == emptyValue || claimed == verifiedAccountID {
			return nil
		}
		if canon := authcred.CanonicalAccountID(projectRoot, claimed); canon != emptyValue && canon == verifiedAccountID {
			return nil
		}
		return &JSONRPCError{
			Code:    Unauthenticated,
			Message: "Authentication failed: supplied account_id does not match verified mTLS client certificate identity",
		}
	}

	if clientInfo != nil {
		if err := checkClaim(clientInfo[clientInfoAccountID]); err != nil {
			return err
		}
		if err := checkClaim(clientInfo["accountId"]); err != nil {
			return err
		}
	}
	if initParams.Capabilities != nil {
		if err := checkClaim(initParams.Capabilities[clientInfoAccountID]); err != nil {
			return err
		}
		if err := checkClaim(initParams.Capabilities["accountId"]); err != nil {
			return err
		}
	}
	return nil
}

// authenticateFromVerifiedMTLS authenticates a multiClient connection using a CA-verified mTLS
// client certificate bound to the connection context. Returns handled=false when the transport
// does not present a verified peer certificate chain.
func (s *Server) authenticateFromVerifiedMTLS(ctx context.Context, clientInfo map[string]any, initParams InitializeParams) (map[string]any, string, bool, error) {
	cs := getMCPConnectionState(ctx)
	if cs == nil {
		return nil, emptyValue, false, nil
	}
	tlsState := cs.getTLSConnectionState()
	if !hasVerifiedMTLSClientCert(tlsState) {
		return nil, emptyValue, false, nil
	}

	projectRoot := s.GetProjectRoot()
	if projectRoot == emptyValue && s.initCtx != nil {
		projectRoot = s.initCtx.ProjectRoot
	}

	leaf := tlsState.VerifiedChains[0][0]
	if hasAgentCertProperties(leaf) {
		return s.authenticateAgentCertMTLS(ctx, leaf, projectRoot, clientInfo, initParams)
	}

	identity, err := extractVerifiedMTLSIdentity(tlsState)
	if err != nil {
		return nil, emptyValue, true, &JSONRPCError{
			Code:    Unauthenticated,
			Message: fmt.Sprintf("Authentication failed: %v", err),
		}
	}

	resolvedAccountID, roles, permissions, err := s.resolveAndVerifyMTLSAccount(identity, projectRoot, clientInfo, initParams)
	if err != nil {
		return nil, emptyValue, true, err
	}

	clientInfo = applyAuthenticatedClientInfo(clientInfo, resolvedAccountID, roles, permissions)

	if s.getTraceWriter() != nil {
		s.traceLogf("[MCP_INFO] Authenticated mTLS client certificate: account_id=%s", resolvedAccountID)
	}
	return clientInfo, resolvedAccountID, true, nil
}

func (s *Server) authenticateAgentCertMTLS(
	ctx context.Context,
	leaf *x509.Certificate,
	projectRoot string,
	clientInfo map[string]any,
	initParams InitializeParams,
) (map[string]any, string, bool, error) {
	claims, err := extractVerifiedAgentCertClaims(leaf, projectRoot, s.getExpectedProjectID())
	if err != nil {
		return nil, emptyValue, true, &JSONRPCError{
			Code:    Unauthenticated,
			Message: fmt.Sprintf("Authentication failed: %v", err),
		}
	}

	if err := s.verifyMTLSSession(ctx, claims.SessionID, claims.AccountID); err != nil {
		return nil, emptyValue, true, &JSONRPCError{
			Code:    Unauthenticated,
			Message: fmt.Sprintf("Authentication failed: %v", err),
		}
	}

	resolvedAccountID, accountRoles, permissions, err := s.resolveAndVerifyMTLSAccount(claims.AccountID, projectRoot, clientInfo, initParams)
	if err != nil {
		return nil, emptyValue, true, err
	}

	effectiveRoles := claims.Roles
	if len(effectiveRoles) == 0 {
		effectiveRoles = accountRoles
	}

	clientInfo = applyAuthenticatedClientInfo(clientInfo, resolvedAccountID, effectiveRoles, permissions)
	clientInfo[clientInfoSessionID] = claims.SessionID
	clientInfo["project_id"] = claims.ProjectID
	clientInfo[objects.FieldKeySeatID] = claims.SeatID

	if s.getTraceWriter() != nil {
		s.traceLogf("[MCP_INFO] Authenticated Project CA mTLS agent certificate: account_id=%s session_id=%s project_id=%s",
			resolvedAccountID, claims.SessionID, claims.ProjectID)
	}
	return clientInfo, resolvedAccountID, true, nil
}

func (s *Server) resolveAndVerifyMTLSAccount(
	identityOrAccount string,
	projectRoot string,
	clientInfo map[string]any,
	initParams InitializeParams,
) (string, []string, []string, error) {
	resolvedAccountID, roles, permissions, err := s.resolveVerifiedMTLSAccount(identityOrAccount, projectRoot)
	if err != nil {
		return emptyValue, nil, nil, &JSONRPCError{
			Code:    Unauthenticated,
			Message: fmt.Sprintf("Authentication failed: %v", err),
		}
	}
	if err := verifyClaimedAccountMatchesMTLS(projectRoot, resolvedAccountID, clientInfo, initParams); err != nil {
		return emptyValue, nil, nil, err
	}
	return resolvedAccountID, roles, permissions, nil
}

func applyAuthenticatedClientInfo(clientInfo map[string]any, accountID string, roles, permissions []string) map[string]any {
	if clientInfo == nil {
		clientInfo = make(map[string]any)
	}
	clientInfo[clientInfoAccountID] = accountID
	delete(clientInfo, clientInfoRoles)
	delete(clientInfo, clientInfoPermissions)
	if len(roles) > 0 {
		clientInfo[clientInfoRoles] = stringsToAnySlice(roles)
	}
	if len(permissions) > 0 {
		clientInfo[clientInfoPermissions] = stringsToAnySlice(permissions)
	}
	return clientInfo
}

func hasAgentCertProperties(leaf *x509.Certificate) bool {
	if leaf == nil {
		return false
	}
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(pki.OIDAccountID) ||
			ext.Id.Equal(pki.OIDRoles) ||
			ext.Id.Equal(pki.OIDSessionID) ||
			ext.Id.Equal(pki.OIDProjectID) {
			return true
		}
	}
	for _, u := range leaf.URIs {
		if u != nil && strings.EqualFold(u.Scheme, mtlsURISchemeZQK) &&
			(strings.EqualFold(u.Host, mtlsURISessionSegment) || strings.EqualFold(u.Host, mtlsURISeatSegment)) {
			return true
		}
	}
	return false
}

func extractVerifiedAgentCertClaims(leaf *x509.Certificate, projectRoot, expectedProjectID string) (pki.AgentCertClaims, error) {
	if leaf == nil {
		return pki.AgentCertClaims{}, errNoVerifiedMTLSClientCert
	}
	now := time.Now().UTC()
	var claims pki.AgentCertClaims
	var err error
	if projectRoot != emptyValue {
		_, pool, caErr := pki.LoadProjectCA(projectRoot)
		switch {
		case caErr == nil:
			claims, err = pki.VerifyAgentCert(leaf, pool, now)
		case errors.Is(caErr, pki.ErrMissingProjectCA):
			if err = verifyCertificateTimeBounds(leaf, now); err == nil {
				claims, err = pki.ParseAgentCertClaims(leaf)
			}
		default:
			return pki.AgentCertClaims{}, caErr
		}
	} else {
		if err = verifyCertificateTimeBounds(leaf, now); err == nil {
			claims, err = pki.ParseAgentCertClaims(leaf)
		}
	}
	if err != nil {
		return pki.AgentCertClaims{}, err
	}
	if expectedProjectID != emptyValue && claims.ProjectID != expectedProjectID {
		return pki.AgentCertClaims{}, errfmt.Errorf("mTLS certificate project_id %q does not match expected project %q", claims.ProjectID, expectedProjectID)
	}
	return claims, nil
}

func verifyCertificateTimeBounds(leaf *x509.Certificate, now time.Time) error {
	if now.Before(leaf.NotBefore) {
		return errfmt.Errorf("mTLS client certificate is not yet valid (not_before=%s)", leaf.NotBefore.Format(time.RFC3339))
	}
	if now.After(leaf.NotAfter) {
		return errfmt.Errorf("mTLS client certificate is expired (not_after=%s)", leaf.NotAfter.Format(time.RFC3339))
	}
	return nil
}

func (s *Server) verifyMTLSSession(ctx context.Context, sessionID, accountID string) error {
	if verifier := s.getSessionVerifier(); verifier != nil {
		return verifier.VerifySession(ctx, sessionID, accountID)
	}
	if s.storageProvider != nil {
		sessionObj, err := s.storageProvider.Read(ctx, pkgctx.NewSystemSecurityContext(), sessionID)
		if err != nil {
			return errfmt.Errorf("session %q verification failed: %v", sessionID, err)
		}
		return ValidateKernelSessionObject(sessionObj, accountID, time.Now().UTC())
	}
	return nil
}

// ValidateKernelSessionObject checks that a Knowledge Kernel session object (SES-*) is active,
// not revoked, not expired, and (when account_id is recorded) bound to expectedAccountID.
func ValidateKernelSessionObject(sessionObj map[string]any, expectedAccountID string, now time.Time) error {
	if sessionObj == nil {
		return errfmt.Errorf("session not found")
	}
	if kind := strings.TrimSpace(objects.GetString(sessionObj, objects.FieldKeyKind)); kind != emptyValue &&
		kind != objects.KindZqkSession && kind != objects.KindMcpSession {
		return errfmt.Errorf("object kind %q is not a session", kind)
	}
	if revoked, ok := sessionObj[objects.FieldKeyRevoked].(bool); ok && revoked {
		return errfmt.Errorf("session is revoked")
	}
	if revokedAt := strings.TrimSpace(objects.GetString(sessionObj, objects.FieldKeyRevokedAt)); revokedAt != emptyValue {
		return errfmt.Errorf("session is revoked (revoked_at=%s)", revokedAt)
	}
	status := strings.ToLower(strings.TrimSpace(objects.GetString(sessionObj, objects.FieldKeyStatus)))
	switch status {
	case objects.ObjectStatusActive, objects.ObjectStatusInProgress, "open":
	default:
		return errfmt.Errorf("session is not active (status=%q)", status)
	}
	if expiresRaw := strings.TrimSpace(objects.GetString(sessionObj, "expires_at")); expiresRaw != emptyValue {
		exp, err := time.Parse(time.RFC3339Nano, expiresRaw)
		if err != nil {
			return errfmt.Errorf("session has invalid expires_at %q", expiresRaw)
		}
		if now.IsZero() {
			now = time.Now().UTC()
		}
		if !now.Before(exp) {
			return errfmt.Errorf("session is expired (expires_at=%s)", expiresRaw)
		}
	}
	if expectedAccountID != emptyValue {
		if sessAcc := strings.TrimSpace(objects.GetString(sessionObj, objects.FieldKeyAccountID)); sessAcc != emptyValue && sessAcc != expectedAccountID {
			return errfmt.Errorf("session account_id %q does not match certificate account_id %q", sessAcc, expectedAccountID)
		}
	}
	return nil
}

func stringsToAnySlice(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
