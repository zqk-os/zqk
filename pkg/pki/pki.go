// Package pki implements human-controlled Project CA initialization and
// session-bound agent X.509 certificate issuance, claim extraction, and verification.
package pki

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// SecretNamespacePKI is the SecretStore namespace for PKI key material.
	SecretNamespacePKI = "pki"
	// SecretKeyProjectCAKey is the SecretStore key name for the Project CA private key.
	SecretKeyProjectCAKey = "project_ca/key"

	// DefaultAgentCertTTL is the default lifetime for short-lived agent client certificates.
	DefaultAgentCertTTL = 24 * time.Hour
	// DefaultProjectCACertTTL is the default lifetime for a newly initialized Project CA certificate.
	DefaultProjectCACertTTL = 10 * 365 * 24 * time.Hour

	caDirName       = "pki"
	caCertFileName  = "ca.crt"
	revokedFileName = "revoked.json"

	uriSchemeZQK   = "zqk"
	uriHostAccount = "account"
	uriHostSession = "session"
	uriHostSeat    = "seat"
	uriHostPersona = "persona"

	clockSkewAllowance = 1 * time.Minute
)

var (
	// OIDAccountID is the ZQK X.509 extension OID for account_id (1.3.6.1.4.1.61999.1.1).
	OIDAccountID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 61999, 1, 1}
	// OIDRoles is the ZQK X.509 extension OID for comma-separated RBAC roles (1.3.6.1.4.1.61999.1.2).
	OIDRoles = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 61999, 1, 2}
	// OIDSessionID is the ZQK X.509 extension OID for session_id (1.3.6.1.4.1.61999.1.3).
	OIDSessionID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 61999, 1, 3}
	// OIDProjectID is the ZQK X.509 extension OID for project_id (1.3.6.1.4.1.61999.1.4).
	OIDProjectID = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 61999, 1, 4}
	// OIDPersonaRef is the ZQK X.509 extension OID for persona_ref (1.3.6.1.4.1.61999.1.5).
	OIDPersonaRef = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 61999, 1, 5}

	// ErrMissingProjectCA indicates the Project CA certificate or private key is absent.
	ErrMissingProjectCA = errors.New("project CA not found")
	// ErrInvalidCertRequest indicates an agent certificate request failed validation.
	ErrInvalidCertRequest = errors.New("invalid agent certificate request")
	// ErrInvalidAgentCert indicates a leaf certificate is missing required ZQK claims or failed validation.
	ErrInvalidAgentCert = errors.New("invalid agent certificate")
)

// AgentCertRequest describes parameters for issuing a session-bound agent client certificate.
type AgentCertRequest struct {
	ProjectID  string
	AccountID  string
	SeatID     string
	SessionID  string
	PersonaRef string
	Roles      []string
	TTL        time.Duration
}

// IssuedAgentCert holds the signed leaf certificate and its PEM-encoded cert and private key.
type IssuedAgentCert struct {
	Certificate *x509.Certificate
	CertPEM     []byte
	KeyPEM      []byte
}

// String redacts private key material if an IssuedAgentCert is ever formatted.
func (c IssuedAgentCert) String() string {
	var serial string
	if c.Certificate != nil && c.Certificate.SerialNumber != nil {
		serial = c.Certificate.SerialNumber.String()
	}
	return fmt.Sprintf("IssuedAgentCert{serial:%q, key:%s}", serial, secretstore.RedactedPlaceholder)
}

// GoString redacts private key material if an IssuedAgentCert is formatted with %#v.
func (c IssuedAgentCert) GoString() string {
	return c.String()
}

// AgentCertClaims holds the verified ZQK identity, session, seat, persona, project, and role claims
// extracted from an agent X.509 client certificate.
type AgentCertClaims struct {
	ProjectID  string
	AccountID  string
	SeatID     string
	SessionID  string
	PersonaRef string
	Roles      []string
}

// ProjectCACertPath returns the canonical path to the public Project CA certificate (.zqk/pki/ca.crt).
func ProjectCACertPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, caDirName, caCertFileName)
}

// InitProjectCA generates an ECDSA P-256 Project CA keypair and self-signed CA certificate,
// storing the CA private key PEM strictly in store (under pki/project_ca/key) and writing
// the public CA certificate to .zqk/pki/ca.crt.
func InitProjectCA(ctx context.Context, store secretstore.Store, projectRoot, projectID string) (*x509.Certificate, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: secret store must not be nil", ErrMissingProjectCA)
	}
	if err := strutil.ErrorOnBlank(projectRoot, "%w: project root must not be empty", ErrInvalidCertRequest); err != nil {
		return nil, err
	}
	if err := validateIdentifier(projectID, "project_id"); err != nil {
		return nil, err
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate project CA key: %w", err)
	}

	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	ski := subjectKeyID(&caKey.PublicKey)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         fmt.Sprintf("ZQK Project CA (%s)", projectID),
			Organization:       []string{"ZQK"},
			OrganizationalUnit: []string{projectID},
		},
		NotBefore:             now.Add(-clockSkewAllowance),
		NotAfter:              now.Add(DefaultProjectCACertTTL),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		SubjectKeyId:          ski,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("sign project CA certificate: %w", err)
	}
	caCert, err := x509.ParseCertificate(derBytes)
	if err != nil {
		return nil, fmt.Errorf("parse project CA certificate: %w", err)
	}

	keyDER, err := x509.MarshalECPrivateKey(caKey)
	if err != nil {
		return nil, fmt.Errorf("marshal project CA private key: %w", err)
	}
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))

	secretKey, err := secretstore.FormatKey(projectID, SecretNamespacePKI, SecretKeyProjectCAKey)
	if err != nil {
		return nil, fmt.Errorf("format project CA secret key: %w", err)
	}
	if err := store.Set(ctx, secretKey, keyPEM); err != nil {
		return nil, secretstore.WrapError("set", secretKey, err, nil, keyPEM)
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	certPath := ProjectCACertPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(certPath), paths.DirPerm755); err != nil {
		return nil, fmt.Errorf("create project PKI directory: %w", err)
	}
	if err := fileutil.WriteFileAtomic(certPath, certPEM, paths.FilePerm644); err != nil {
		return nil, fmt.Errorf("write project CA certificate: %w", err)
	}

	return caCert, nil
}

// LoadProjectCA loads and validates the public Project CA certificate from .zqk/pki/ca.crt
// and returns the parsed certificate along with an x509.CertPool containing it.
func LoadProjectCA(projectRoot string) (*x509.Certificate, *x509.CertPool, error) {
	if err := strutil.ErrorOnBlank(projectRoot, "%w: project root must not be empty", ErrMissingProjectCA); err != nil {
		return nil, nil, err
	}
	certPath := ProjectCACertPath(projectRoot)
	certPEM, err := fileutil.ReadFile(certPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("%w: %s", ErrMissingProjectCA, certPath)
		}
		return nil, nil, fmt.Errorf("read project CA certificate: %w", err)
	}

	block, _ := pem.Decode(certPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, nil, fmt.Errorf("%w: invalid PEM block in %s", ErrMissingProjectCA, certPath)
	}

	caCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: parse CA certificate: %v", ErrMissingProjectCA, err)
	}
	if !caCert.IsCA {
		return nil, nil, fmt.Errorf("%w: certificate in %s is not a CA", ErrMissingProjectCA, certPath)
	}

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return caCert, pool, nil
}

// IssueAgentCert issues a short-lived ECDSA P-256 client certificate bound to a session,
// account, seat, project, and RBAC roles, signed by the Project CA key stored in store.
func IssueAgentCert(ctx context.Context, store secretstore.Store, projectRoot string, req AgentCertRequest) (*IssuedAgentCert, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: secret store must not be nil", ErrMissingProjectCA)
	}
	if err := strutil.ErrorOnBlank(projectRoot, "%w: project root must not be empty", ErrInvalidCertRequest); err != nil {
		return nil, err
	}
	if err := validateCertRequest(req); err != nil {
		return nil, err
	}

	ttl := req.TTL
	if ttl == 0 {
		ttl = DefaultAgentCertTTL
	}

	caCert, _, err := LoadProjectCA(projectRoot)
	if err != nil {
		return nil, err
	}

	secretKey, err := secretstore.FormatKey(req.ProjectID, SecretNamespacePKI, SecretKeyProjectCAKey)
	if err != nil {
		return nil, fmt.Errorf("format project CA secret key: %w", err)
	}
	caKeyPEM, err := store.Get(ctx, secretKey)
	if err != nil {
		if errors.Is(err, secretstore.ErrSecretNotFound) {
			return nil, fmt.Errorf("%w: CA private key missing from secret store", ErrMissingProjectCA)
		}
		return nil, secretstore.WrapError("get", secretKey, err, nil, caKeyPEM)
	}

	caKey, err := parseECPrivateKeyPEM(caKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid CA private key in secret store", ErrMissingProjectCA)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate agent key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, err
	}

	rolesCSV := normalizeRolesCSV(req.Roles)
	extensions, err := buildAgentExtensions(req.AccountID, rolesCSV, req.SessionID, req.ProjectID, req.PersonaRef)
	if err != nil {
		return nil, err
	}

	sanURIs := []*url.URL{
		{Scheme: uriSchemeZQK, Host: uriHostAccount, Path: "/" + req.AccountID},
		{Scheme: uriSchemeZQK, Host: uriHostSession, Path: "/" + req.SessionID},
		{Scheme: uriSchemeZQK, Host: uriHostSeat, Path: "/" + req.SeatID},
	}
	if req.PersonaRef != "" {
		sanURIs = append(sanURIs, &url.URL{Scheme: uriSchemeZQK, Host: uriHostPersona, Path: "/" + req.PersonaRef})
	}

	now := time.Now().UTC()
	leafTmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:         req.AccountID,
			OrganizationalUnit: []string{req.SeatID},
		},
		NotBefore:             now.Add(-clockSkewAllowance),
		NotAfter:              now.Add(ttl),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		SubjectKeyId:          subjectKeyID(&leafKey.PublicKey),
		AuthorityKeyId:        caCert.SubjectKeyId,
		URIs:                  sanURIs,
		ExtraExtensions:       extensions,
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("sign agent certificate: %w", err)
	}
	leafCert, err := x509.ParseCertificate(leafDER)
	if err != nil {
		return nil, fmt.Errorf("parse signed agent certificate: %w", err)
	}

	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return nil, fmt.Errorf("marshal agent private key: %w", err)
	}

	return &IssuedAgentCert{
		Certificate: leafCert,
		CertPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		KeyPEM:      pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER}),
	}, nil
}

// ParseAgentCertClaims extracts and validates AccountID, Roles, SessionID, SeatID, PersonaRef, and ProjectID
// from a leaf certificate's ZQK SAN URIs and custom X.509 OID extensions.
func ParseAgentCertClaims(leaf *x509.Certificate) (AgentCertClaims, error) {
	if leaf == nil {
		return AgentCertClaims{}, fmt.Errorf("%w: certificate must not be nil", ErrInvalidAgentCert)
	}

	sanAccount, sanSession, sanSeat, sanPersona, err := parseSANClaims(leaf.URIs)
	if err != nil {
		return AgentCertClaims{}, err
	}

	extAccount, extRoles, extSession, extProject, extPersona, err := parseOIDClaims(leaf.Extensions)
	if err != nil {
		return AgentCertClaims{}, err
	}

	if sanAccount == "" || sanSession == "" || sanSeat == "" {
		return AgentCertClaims{}, fmt.Errorf("%w: missing required zqk:// SAN URI (account, session, seat)", ErrInvalidAgentCert)
	}
	if extAccount == "" || extSession == "" || extProject == "" {
		return AgentCertClaims{}, fmt.Errorf("%w: missing required ZQK X.509 OID extension", ErrInvalidAgentCert)
	}
	if sanAccount != extAccount {
		return AgentCertClaims{}, fmt.Errorf("%w: account_id mismatch between SAN (%s) and OID (%s)", ErrInvalidAgentCert, sanAccount, extAccount)
	}
	if sanSession != extSession {
		return AgentCertClaims{}, fmt.Errorf("%w: session_id mismatch between SAN (%s) and OID (%s)", ErrInvalidAgentCert, sanSession, extSession)
	}
	if sanPersona != "" && extPersona != "" && sanPersona != extPersona {
		return AgentCertClaims{}, fmt.Errorf("%w: persona_ref mismatch between SAN (%s) and OID (%s)", ErrInvalidAgentCert, sanPersona, extPersona)
	}
	personaRef := extPersona
	if personaRef == "" {
		personaRef = sanPersona
	}

	return AgentCertClaims{
		ProjectID:  extProject,
		AccountID:  extAccount,
		SeatID:     sanSeat,
		SessionID:  extSession,
		PersonaRef: personaRef,
		Roles:      splitRolesCSV(extRoles),
	}, nil
}

// VerifyAgentCert verifies that leaf chains to pool at time now for client authentication
// and returns its validated AgentCertClaims.
func VerifyAgentCert(leaf *x509.Certificate, pool *x509.CertPool, now time.Time) (AgentCertClaims, error) {
	if leaf == nil {
		return AgentCertClaims{}, fmt.Errorf("%w: certificate must not be nil", ErrInvalidAgentCert)
	}
	if pool == nil {
		return AgentCertClaims{}, fmt.Errorf("%w: CA pool must not be nil", ErrMissingProjectCA)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       pool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return AgentCertClaims{}, fmt.Errorf("%w: %v", ErrInvalidAgentCert, err)
	}

	return ParseAgentCertClaims(leaf)
}

func validateCertRequest(req AgentCertRequest) error {
	if err := validateIdentifier(req.ProjectID, "project_id"); err != nil {
		return err
	}
	if err := validateIdentifier(req.AccountID, "account_id"); err != nil {
		return err
	}
	if err := validateIdentifier(req.SeatID, "seat_id"); err != nil {
		return err
	}
	if err := validateIdentifier(req.SessionID, "session_id"); err != nil {
		return err
	}
	if req.PersonaRef != "" {
		if err := validateIdentifier(req.PersonaRef, "persona_ref"); err != nil {
			return err
		}
	}
	if req.TTL < 0 {
		return fmt.Errorf("%w: ttl must not be negative", ErrInvalidCertRequest)
	}
	return nil
}

func validateIdentifier(val, field string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || trimmed != val {
		return fmt.Errorf("%w: %s must be non-empty without surrounding whitespace", ErrInvalidCertRequest, field)
	}
	if strings.ContainsAny(val, "/\\ \t\r\n?#") {
		return fmt.Errorf("%w: %s contains invalid characters", ErrInvalidCertRequest, field)
	}
	return nil
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("generate serial number: %w", err)
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	return serial, nil
}

func subjectKeyID(pub *ecdsa.PublicKey) []byte {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256(der)
	return sum[:]
}

func parseECPrivateKeyPEM(keyPEM string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(keyPEM))
	if block == nil {
		return nil, errors.New("invalid PEM")
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ecKey, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not ECDSA")
	}
	return ecKey, nil
}

func buildAgentExtensions(accountID, rolesCSV, sessionID, projectID, personaRef string) ([]pkix.Extension, error) {
	items := []struct {
		oid asn1.ObjectIdentifier
		val string
	}{
		{oid: OIDAccountID, val: accountID},
		{oid: OIDRoles, val: rolesCSV},
		{oid: OIDSessionID, val: sessionID},
		{oid: OIDProjectID, val: projectID},
	}
	if personaRef != "" {
		items = append(items, struct {
			oid asn1.ObjectIdentifier
			val string
		}{oid: OIDPersonaRef, val: personaRef})
	}

	exts := make([]pkix.Extension, 0, len(items))
	for _, item := range items {
		encoded, err := asn1.Marshal(item.val)
		if err != nil {
			return nil, fmt.Errorf("encode X.509 extension %s: %w", item.oid.String(), err)
		}
		exts = append(exts, pkix.Extension{
			Id:       item.oid,
			Critical: false,
			Value:    encoded,
		})
	}
	return exts, nil
}

func parseSANClaims(uris []*url.URL) (accountID, sessionID, seatID, personaRef string, err error) {
	for _, u := range uris {
		if u == nil || !strings.EqualFold(u.Scheme, uriSchemeZQK) {
			continue
		}
		if u.RawQuery != "" || u.Fragment != "" {
			return "", "", "", "", fmt.Errorf("%w: malformed SAN URI %q", ErrInvalidAgentCert, u.String())
		}
		val := strings.TrimPrefix(u.Path, "/")
		if val == "" || strings.ContainsAny(val, "/ \t\r\n") {
			return "", "", "", "", fmt.Errorf("%w: malformed SAN URI %q", ErrInvalidAgentCert, u.String())
		}
		switch strings.ToLower(u.Host) {
		case uriHostAccount:
			if accountID != "" && accountID != val {
				return "", "", "", "", fmt.Errorf("%w: conflicting account SAN URIs", ErrInvalidAgentCert)
			}
			accountID = val
		case uriHostSession:
			if sessionID != "" && sessionID != val {
				return "", "", "", "", fmt.Errorf("%w: conflicting session SAN URIs", ErrInvalidAgentCert)
			}
			sessionID = val
		case uriHostSeat:
			if seatID != "" && seatID != val {
				return "", "", "", "", fmt.Errorf("%w: conflicting seat SAN URIs", ErrInvalidAgentCert)
			}
			seatID = val
		case uriHostPersona:
			if personaRef != "" && personaRef != val {
				return "", "", "", "", fmt.Errorf("%w: conflicting persona SAN URIs", ErrInvalidAgentCert)
			}
			personaRef = val
		}
	}
	return accountID, sessionID, seatID, personaRef, nil
}

func parseOIDClaims(exts []pkix.Extension) (accountID, rolesCSV, sessionID, projectID, personaRef string, err error) {
	for _, ext := range exts {
		switch {
		case ext.Id.Equal(OIDAccountID):
			accountID, err = decodeASN1String(ext.Value)
		case ext.Id.Equal(OIDRoles):
			rolesCSV, err = decodeASN1String(ext.Value)
		case ext.Id.Equal(OIDSessionID):
			sessionID, err = decodeASN1String(ext.Value)
		case ext.Id.Equal(OIDProjectID):
			projectID, err = decodeASN1String(ext.Value)
		case ext.Id.Equal(OIDPersonaRef):
			personaRef, err = decodeASN1String(ext.Value)
		default:
			continue
		}
		if err != nil {
			return "", "", "", "", "", fmt.Errorf("%w: invalid OID extension %s: %v", ErrInvalidAgentCert, ext.Id.String(), err)
		}
	}
	return accountID, rolesCSV, sessionID, projectID, personaRef, nil
}

func decodeASN1String(raw []byte) (string, error) {
	var out string
	rest, err := asn1.Unmarshal(raw, &out)
	if err != nil {
		return "", err
	}
	if len(rest) != 0 {
		return "", errors.New("trailing bytes in ASN.1 string")
	}
	return out, nil
}

func normalizeRolesCSV(roles []string) string {
	cleaned := make([]string, 0, len(roles))
	seen := make(map[string]struct{}, len(roles))
	for _, r := range roles {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		cleaned = append(cleaned, trimmed)
	}
	return strings.Join(cleaned, ",")
}

func splitRolesCSV(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// RevocationEntry records a revoked agent certificate serial or session.
type RevocationEntry struct {
	SessionID string `json:"session_id,omitempty" yaml:"session_id,omitempty"`
	Serial    string `json:"serial,omitempty" yaml:"serial,omitempty"`
	Reason    string `json:"reason,omitempty" yaml:"reason,omitempty"`
	RevokedAt string `json:"revoked_at" yaml:"revoked_at"`
}

// RevocationList stores revoked agent certificate entries in .zqk/pki/revoked.json.
type RevocationList struct {
	Entries []RevocationEntry `json:"entries" yaml:"entries"`
}

// RevocationListPath returns the canonical path to .zqk/pki/revoked.json.
func RevocationListPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, caDirName, revokedFileName)
}

// LoadRevocationList reads and parses .zqk/pki/revoked.json, returning an empty list when absent.
func LoadRevocationList(path string) (RevocationList, error) {
	list, err := LoadProjectRevocations(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RevocationList{}, nil
		}
		return RevocationList{}, err
	}
	return list, nil
}

// LoadProjectRevocations reads and parses a Project CA revocation file (either JSON
// RevocationList from .zqk/pki/revoked.json or a PEM/DER-encoded X.509 CRL).
func LoadProjectRevocations(path string) (RevocationList, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return RevocationList{}, fmt.Errorf("read revocation list: %w", err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return RevocationList{}, nil
	}
	if block, _ := pem.Decode(trimmed); block != nil {
		if block.Type != "X509 CRL" {
			return RevocationList{}, fmt.Errorf("parse revocation list: unexpected PEM block %q", block.Type)
		}
		crl, err := x509.ParseRevocationList(block.Bytes)
		if err != nil {
			return RevocationList{}, fmt.Errorf("parse X.509 CRL: %w", err)
		}
		return revocationListFromX509CRL(crl), nil
	}
	if trimmed[0] == '{' {
		var list RevocationList
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return RevocationList{}, fmt.Errorf("parse revocation list: %w", err)
		}
		return list, nil
	}
	if crl, err := x509.ParseRevocationList(data); err == nil {
		return revocationListFromX509CRL(crl), nil
	}
	return RevocationList{}, fmt.Errorf("parse revocation list: unrecognized format in %q", path)
}

func revocationListFromX509CRL(crl *x509.RevocationList) RevocationList {
	if crl == nil || len(crl.RevokedCertificateEntries) == 0 {
		return RevocationList{}
	}
	entries := make([]RevocationEntry, 0, len(crl.RevokedCertificateEntries))
	for _, entry := range crl.RevokedCertificateEntries {
		if entry.SerialNumber == nil {
			continue
		}
		revAt := ""
		if !entry.RevocationTime.IsZero() {
			revAt = entry.RevocationTime.UTC().Format(time.RFC3339)
		}
		entries = append(entries, RevocationEntry{
			Serial:    entry.SerialNumber.String(),
			RevokedAt: revAt,
		})
	}
	return RevocationList{Entries: entries}
}

// IsCertRevoked reports whether either sessionID or serial appears in .zqk/pki/revoked.json.
// Fail-closed: returns an error if the revocation list exists but cannot be read or parsed.
func IsCertRevoked(projectRoot, sessionID, serial string) (bool, error) {
	return IsCertRevokedWithCRL(projectRoot, "", sessionID, serial)
}

// IsCertRevokedWithCRL reports whether either sessionID or serial appears in crlPath
// (when non-empty, fail-closed if missing/corrupt) or the project's default .zqk/pki/revoked.json.
func IsCertRevokedWithCRL(projectRoot, crlPath, sessionID, serial string) (bool, error) {
	var (
		list RevocationList
		err  error
	)
	if trimmedCRL := strings.TrimSpace(crlPath); trimmedCRL != "" {
		list, err = LoadProjectRevocations(trimmedCRL)
	} else {
		if strings.TrimSpace(projectRoot) == "" {
			return false, nil
		}
		list, err = LoadRevocationList(RevocationListPath(projectRoot))
	}
	if err != nil {
		return false, err
	}
	sid := strings.TrimSpace(sessionID)
	ser := strings.TrimSpace(serial)
	for _, entry := range list.Entries {
		if sid != "" && entry.SessionID != "" && entry.SessionID == sid {
			return true, nil
		}
		if ser != "" && entry.Serial != "" && entry.Serial == ser {
			return true, nil
		}
	}
	return false, nil
}
