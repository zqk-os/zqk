package guard

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// ApproversConfigRelPath returns the repo-relative path to the approver public-key binding registry.
func ApproversConfigRelPath() string {
	return path.Join(paths.ProjectDataDir, "config", "approvers.yaml")
}

// AuditorPubKeyRelPath returns the repo-relative path to the project's auditor public key.
func AuditorPubKeyRelPath() string {
	return path.Join(paths.ProjectDataDir, "keystore", "auditor.pub")
}

// ApproverBinding binds an account ID with an approver role to an ECDSA P-256 public key hex.
type ApproverBinding struct {
	AccountID string   `yaml:"account_id" json:"account_id"`
	Roles     []string `yaml:"roles" json:"roles"`
	PublicKey string   `yaml:"public_key" json:"public_key"`
}

// ApproversConfig stores the authorized approver public-key bindings for a project.
type ApproversConfig struct {
	Version   int               `yaml:"version" json:"version"`
	Approvers []ApproverBinding `yaml:"approvers" json:"approvers"`
}

// ApproverIdentity is the authenticated identity derived from an external private key.
type ApproverIdentity struct {
	AccountID  string
	Roles      []string
	PublicKey  string
	PrivateKey *ecdsa.PrivateKey
}

// ApproversConfigPath returns the absolute path to <projectRoot>/<dataDir>/config/approvers.yaml.
func ApproversConfigPath(projectRoot string) string {
	return filepath.Join(projectRoot, filepath.FromSlash(ApproversConfigRelPath()))
}

// IsApproverRole reports whether role grants approval authority.
func IsApproverRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "approver", "admin", "founder", "owner", "security_approver", "security-approver", "role-approver", "role-founder", "role-admin":
		return true
	default:
		return false
	}
}

// HasApproverRole reports whether any role in roles grants approval authority.
func HasApproverRole(roles []string) bool {
	for _, r := range roles {
		if IsApproverRole(r) {
			return true
		}
	}
	return false
}

// GenerateExternalKeyPair generates a new ECDSA P-256 key pair at privKeyPath (which must be
// outside projectRoot when projectRoot is non-empty) and returns the private key and hex public key.
func GenerateExternalKeyPair(privKeyPath string) (*ecdsa.PrivateKey, string, error) {
	if strings.TrimSpace(privKeyPath) == emptyValue {
		return nil, emptyValue, errfmt.Errorf("private key path is required")
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, emptyValue, errfmt.Newf("generate P-256 key").Wrap(err)
	}
	if err := fileutil.MkdirAll(filepath.Dir(privKeyPath), paths.DirPerm700); err != nil {
		return nil, emptyValue, errfmt.Newf("create key directory").Wrap(err)
	}
	der, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, emptyValue, errfmt.Newf("marshal EC private key").Wrap(err)
	}
	block := &pem.Block{Type: "EC PRIVATE KEY", Bytes: der}
	if err := fileutil.WriteSecureFile(privKeyPath, pem.EncodeToMemory(block)); err != nil {
		return nil, emptyValue, errfmt.Newf("write private key %s", privKeyPath).Wrap(err)
	}
	pubHex := PublicKeyHex(&priv.PublicKey)
	return priv, pubHex, nil
}

// PublicKeyHex encodes an ECDSA P-256 public key as 128 lowercase hex characters (X||Y).
func PublicKeyHex(pub *ecdsa.PublicKey) string {
	encoded, ok := ecdsaPublicKeyCoordinatesHex(pub)
	if !ok {
		return emptyValue
	}
	return encoded
}

// LoadPrivateKeyStrict loads an existing ECDSA P-256 private key from keyPath without
// generating a new key on disk.
func LoadPrivateKeyStrict(keyPath string) (*ecdsa.PrivateKey, string, error) {
	resolved := expandKeyPath(keyPath)
	if resolved == emptyValue {
		return nil, emptyValue, errfmt.Errorf("approver private key path is required (pass --key or set %s)", zqkenv.ApproverKey().Name())
	}
	data, err := fileutil.ReadFile(resolved)
	if err != nil {
		return nil, emptyValue, errfmt.Newf("read private key %s", resolved).Wrap(err)
	}
	block := decodeFirstPEMBlock(data)
	if block == nil {
		return nil, emptyValue, errfmt.Errorf("invalid private key %s: no PEM block found", resolved)
	}
	if priv, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		if priv.Curve != elliptic.P256() {
			return nil, emptyValue, errfmt.Errorf("private key %s must use P-256 curve", resolved)
		}
		return priv, PublicKeyHex(&priv.PublicKey), nil
	}
	if pkcs8, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if priv, ok := pkcs8.(*ecdsa.PrivateKey); ok {
			if priv.Curve != elliptic.P256() {
				return nil, emptyValue, errfmt.Errorf("private key %s must use P-256 curve", resolved)
			}
			return priv, PublicKeyHex(&priv.PublicKey), nil
		}
	}
	return nil, emptyValue, errfmt.Errorf("private key %s is not a valid P-256 EC private key", resolved)
}

// EnsureExternalKeyPath rejects private key paths residing inside projectRoot so that an agent
// session with only project-tree access cannot hold or mint approver signatures.
func EnsureExternalKeyPath(projectRoot, keyPath string) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return nil
	}
	resolvedKey := expandKeyPath(keyPath)
	if resolvedKey == emptyValue {
		return errfmt.Errorf("approver private key path is required")
	}
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		return errfmt.Newf("resolve project root").Wrap(err)
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}
	absKey, err := filepath.Abs(resolvedKey)
	if err != nil {
		return errfmt.Newf("resolve key path").Wrap(err)
	}
	if evalKey, err := filepath.EvalSymlinks(absKey); err == nil {
		absKey = evalKey
	}
	if fileutil.IsPathWithinDir(absKey, absRoot) || fileutil.IsPathWithinDir(strings.ToLower(absKey), strings.ToLower(absRoot)) {
		return errfmt.Errorf("approver private key %s must reside outside project root %s (agent-readable project paths are rejected)", absKey, absRoot)
	}
	return nil
}

// ResolveApproverKeyPath resolves the private key path from flag or environment.
func ResolveApproverKeyPath(flagValue string) string {
	if v := strings.TrimSpace(flagValue); v != emptyValue {
		return expandKeyPath(v)
	}
	if v := strings.TrimSpace(zqkenv.ApproverKey().Get()); v != emptyValue {
		return expandKeyPath(v)
	}
	if v := strings.TrimSpace(zqkenv.TraySigningKey().Get()); v != emptyValue {
		return expandKeyPath(v)
	}
	return emptyValue
}

func expandKeyPath(keyPath string) string {
	trimmed := strings.TrimSpace(keyPath)
	if strings.HasPrefix(trimmed, "~/") {
		if home, err := fileutil.UserHomeDir(); err == nil && home != emptyValue {
			return filepath.Join(home, strings.TrimPrefix(trimmed, "~/"))
		}
	}
	return trimmed
}

// SignPayload signs payload bytes with an ECDSA P-256 private key and returns a hex ASN.1 signature.
func SignPayload(priv *ecdsa.PrivateKey, payload []byte) (string, error) {
	if priv == nil {
		return emptyValue, errfmt.Errorf("signing private key is required")
	}
	sum := sha256.Sum256(payload)
	sig, err := ecdsa.SignASN1(rand.Reader, priv, sum[:])
	if err != nil {
		return emptyValue, errfmt.Newf("sign payload").Wrap(err)
	}
	return hex.EncodeToString(sig), nil
}

const (
	p256CoordBytes       = 32
	p256RawPubKeyBytes   = p256CoordBytes * 2
	p256RawPubKeyHexLen  = p256RawPubKeyBytes * 2
	p256UncompressedFlag = 0x04
)

// VerifyRawP256Signature verifies that the given hex-encoded ASN.1 signature is valid
// for the given data bytes against a hex-encoded P-256 public key.
func VerifyRawP256Signature(pubHex string, data []byte, sigHex string) error {
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return fmt.Errorf("invalid signature hex: %w", err)
	}
	if len(pubHex) != p256RawPubKeyHexLen {
		return fmt.Errorf("invalid public key length: expected %d hex chars, got %d", p256RawPubKeyHexLen, len(pubHex))
	}
	pubBytes, err := hex.DecodeString(pubHex)
	if err != nil || len(pubBytes) != p256RawPubKeyBytes {
		return fmt.Errorf("invalid public key hex: %w", err)
	}
	var uncompressed [1 + p256RawPubKeyBytes]byte
	uncompressed[0] = p256UncompressedFlag
	copy(uncompressed[1:], pubBytes)
	if _, err := ecdh.P256().NewPublicKey(uncompressed[:]); err != nil {
		return fmt.Errorf("invalid P-256 public key point: %w", err)
	}
	x := new(big.Int).SetBytes(pubBytes[:p256CoordBytes])
	y := new(big.Int).SetBytes(pubBytes[p256CoordBytes:])
	pub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     x,
		Y:     y,
	}
	hash := sha256.Sum256(data)
	if !ecdsa.VerifyASN1(pub, hash[:], sig) {
		return fmt.Errorf("invalid signature")
	}
	return nil
}

// VerifyPayloadSignature verifies a hex ASN.1 signature against a P-256 public key hex.
func VerifyPayloadSignature(pubHex string, payload []byte, sigHex string) error {
	return VerifyRawP256Signature(strings.TrimSpace(pubHex), payload, strings.TrimSpace(sigHex))
}

// SaveApproversConfig persists approver key bindings to .zqk/config/approvers.yaml.
func SaveApproversConfig(projectRoot string, approvers []ApproverBinding) error {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return errfmt.Errorf("approvers config: project root is required")
	}
	cfgPath := ApproversConfigPath(projectRoot)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		return errfmt.Newf("approvers config: create dir").Wrap(err)
	}
	cfg := ApproversConfig{
		Version:   1,
		Approvers: approvers,
	}
	data, err := yaml.Marshal(&cfg)
	if err != nil {
		return errfmt.Newf("approvers config: marshal").Wrap(err)
	}
	return fileutil.WriteFileAtomic(cfgPath, data, paths.FilePerm644)
}

// LoadApproversConfig reads .zqk/config/approvers.yaml if present.
// Returns (nil, nil) if the file does not exist; returns an error if unreadable or malformed.
func LoadApproversConfig(projectRoot string) ([]ApproverBinding, error) {
	cfgPath := ApproversConfigPath(projectRoot)
	data, err := fileutil.ReadFile(cfgPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Newf("approvers config: read %s", cfgPath).Wrap(err)
	}
	return parseApproversYAML(data, cfgPath)
}

func parseApproversYAML(data []byte, source string) ([]ApproverBinding, error) {
	var cfg ApproversConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, errfmt.Newf("approvers config: parse %s", source).Wrap(err)
	}
	return cfg.Approvers, nil
}

// AuthenticateApprover verifies that keyPath points to an external P-256 private key outside
// projectRoot AND that its public key is bound to an account with an approver role (either in
// .zqk/config/approvers.yaml or on a CAS account object).
func AuthenticateApprover(ctx context.Context, store storage.ObjectStorageProvider, projectRoot, keyPath string) (*ApproverIdentity, error) {
	resolvedKey := ResolveApproverKeyPath(keyPath)
	if resolvedKey == emptyValue {
		return nil, errfmt.Errorf("authenticated approval requires an external approver key (--key or %s)", zqkenv.ApproverKey().Name())
	}
	if err := EnsureExternalKeyPath(projectRoot, resolvedKey); err != nil {
		return nil, err
	}
	priv, pubHex, err := LoadPrivateKeyStrict(resolvedKey)
	if err != nil {
		return nil, err
	}

	// 1. Check .zqk/config/approvers.yaml bindings.
	bindings, err := LoadApproversConfig(projectRoot)
	if err != nil {
		return nil, err
	}
	for _, b := range bindings {
		if strings.EqualFold(strings.TrimSpace(b.PublicKey), pubHex) {
			if strings.TrimSpace(b.AccountID) == emptyValue {
				return nil, errfmt.Errorf("approver key binding has empty account_id")
			}
			roles := b.Roles
			// If CAS storage is available, also cross-check account roles if binding omits them.
			if len(roles) == 0 && store != nil {
				roles = lookupAccountRoles(ctx, store, b.AccountID)
			}
			if !HasApproverRole(roles) {
				return nil, errfmt.Errorf("account %s bound to key does not hold an approver role (roles: %v)", b.AccountID, roles)
			}
			return &ApproverIdentity{
				AccountID:  strings.TrimSpace(b.AccountID),
				Roles:      roles,
				PublicKey:  pubHex,
				PrivateKey: priv,
			}, nil
		}
	}

	// 2. Check CAS account objects with a matching public_key field and approver role.
	if store != nil {
		secCtx := pkgctx.NewSystemSecurityContext()
		if res, listErr := store.List(ctx, secCtx, nil, storage.ListFilter{Kind: objects.KindAccount}); listErr == nil {
			for _, acct := range res.Objects {
				acctPub, _ := acct["public_key"].(string)
				if !strings.EqualFold(strings.TrimSpace(acctPub), pubHex) {
					continue
				}
				acctID, _ := acct[objects.FieldKeyID].(string)
				roles := extractRolesFromObject(acct)
				if !HasApproverRole(roles) {
					return nil, errfmt.Errorf("account %s bound to key does not hold an approver role (roles: %v)", acctID, roles)
				}
				return &ApproverIdentity{
					AccountID:  strings.TrimSpace(acctID),
					Roles:      roles,
					PublicKey:  pubHex,
					PrivateKey: priv,
				}, nil
			}
		}
	}

	return nil, errfmt.Errorf(
		"unregistered approver key: public key %s... is not bound to any account with an approver role (register in %s as approvers: [{account_id: <ACC-ID>, public_key: <128-hex>}] or on a CAS account object)",
		shortHex(pubHex), ApproversConfigRelPath(),
	)
}

func lookupAccountRoles(ctx context.Context, store storage.ObjectStorageProvider, accountID string) []string {
	if store == nil || strings.TrimSpace(accountID) == emptyValue {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	raw, err := store.Read(ctx, secCtx, accountID)
	if err != nil || raw == nil {
		return nil
	}
	return extractRolesFromObject(raw)
}

func lookupAccountRolesFromDisk(projectRoot, accountID string) []string {
	id := strings.TrimSpace(accountID)
	if strings.TrimSpace(projectRoot) == emptyValue || id == emptyValue {
		return nil
	}
	accountsDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.ProcessSubdir, "accounts")
	directPath := filepath.Join(accountsDir, id+".yaml")
	if data, err := fileutil.ReadFile(directPath); err == nil {
		var obj map[string]any
		if yaml.Unmarshal(data, &obj) == nil && obj != nil {
			return extractRolesFromObject(obj)
		}
	}
	entries, err := fileutil.ReadDir(accountsDir)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, readErr := fileutil.ReadFile(filepath.Join(accountsDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var obj map[string]any
		if yaml.Unmarshal(data, &obj) != nil || obj == nil {
			continue
		}
		if objID, _ := obj[objects.FieldKeyID].(string); strings.EqualFold(strings.TrimSpace(objID), id) {
			return extractRolesFromObject(obj)
		}
	}
	return nil
}

func extractRolesFromObject(obj map[string]any) []string {
	var roles []string
	for _, key := range []string{"role", "role_id"} {
		if s := strings.TrimSpace(objects.StringField(obj, key)); s != emptyValue {
			roles = append(roles, s)
		}
	}
	for _, key := range []string{"roles", "role_ids"} {
		switch vals := obj[key].(type) {
		case []string:
			for _, v := range vals {
				if strings.TrimSpace(v) != emptyValue {
					roles = append(roles, strings.TrimSpace(v))
				}
			}
		case []any:
			for _, item := range vals {
				if s, ok := item.(string); ok && strings.TrimSpace(s) != emptyValue {
					roles = append(roles, strings.TrimSpace(s))
				}
			}
		}
	}
	return roles
}

// ResolveTrustedPublicKeys returns all trusted approver public keys (hex) for verifying
// grants and override tokens. If gitRef is non-empty, keys are read exclusively from that
// git ref (Capability 7: verification without local trust).
func ResolveTrustedPublicKeys(ctx context.Context, projectRoot, gitRef string) ([]string, error) {
	if strings.TrimSpace(gitRef) != emptyValue {
		return loadTrustedPublicKeysFromGitRef(ctx, projectRoot, strings.TrimSpace(gitRef))
	}
	return loadLocalTrustedPublicKeys(projectRoot)
}

func loadLocalTrustedPublicKeys(projectRoot string) ([]string, error) {
	collector := newTrustedPublicKeyCollector()
	addKey := collector.add

	bindings, err := LoadApproversConfig(projectRoot)
	if err != nil {
		return nil, err
	}
	for _, b := range bindings {
		roles := b.Roles
		if len(roles) == 0 && strings.TrimSpace(b.AccountID) != emptyValue {
			roles = lookupAccountRolesFromDisk(projectRoot, b.AccountID)
		}
		if HasApproverRole(roles) {
			addKey(b.PublicKey)
		}
	}

	pubPath := filepath.Join(projectRoot, filepath.FromSlash(AuditorPubKeyRelPath()))
	if data, err := fileutil.ReadFile(pubPath); err == nil {
		if parsed, parseErr := parsePublicKeyBytes(data); parseErr == nil {
			addKey(parsed)
		}
	}

	if len(collector.keys) == 0 {
		return nil, errfmt.Errorf("no trusted approver public keys found in %s or %s", ApproversConfigRelPath(), AuditorPubKeyRelPath())
	}
	return collector.keys, nil
}

func loadTrustedPublicKeysFromGitRef(ctx context.Context, projectRoot, gitRef string) ([]string, error) {
	verifyCmd := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "rev-parse", "--verify", "--quiet", gitRef+"^{commit}")
	if out, err := verifyCmd.CombinedOutput(); err != nil {
		return nil, errfmt.Errorf("trusted public key: invalid git ref %q: %s", gitRef, strings.TrimSpace(string(out)))
	}

	collector := newTrustedPublicKeyCollector()
	addKey := collector.add

	// Try approvers.yaml from gitRef
	appSpec := gitRef + ":" + ApproversConfigRelPath()
	if data, err := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "show", appSpec).Output(); err == nil {
		bindings, parseErr := parseApproversYAML(data, appSpec)
		if parseErr != nil {
			return nil, parseErr
		}
		for _, b := range bindings {
			if HasApproverRole(b.Roles) {
				addKey(b.PublicKey)
			}
		}
	}

	// Try auditor.pub from gitRef
	pubSpec := gitRef + ":" + AuditorPubKeyRelPath()
	if data, err := execwrap.CommandContext(ctx, "git", "-C", projectRoot, "show", pubSpec).Output(); err == nil {
		if parsed, parseErr := parsePublicKeyBytes(data); parseErr == nil {
			addKey(parsed)
		}
	}

	if len(collector.keys) == 0 {
		return nil, errfmt.Errorf("no trusted public keys found at git ref %q (%s or %s)", gitRef, ApproversConfigRelPath(), AuditorPubKeyRelPath())
	}
	return collector.keys, nil
}

func decodeFirstPEMBlock(data []byte) *pem.Block {
	block, rest := pem.Decode(data)
	if block == nil || len(rest) == len(data) {
		return nil
	}
	return block
}

func parsePublicKeyBytes(data []byte) (string, error) {
	block := decodeFirstPEMBlock(data)
	if block != nil && block.Type == "PUBLIC KEY" {
		pubInterface, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return emptyValue, err
		}
		if ecPub, ok := pubInterface.(*ecdsa.PublicKey); ok && ecPub.Curve == elliptic.P256() {
			return PublicKeyHex(ecPub), nil
		}
	}
	raw := strings.TrimSpace(string(data))
	if len(raw) == 128 {
		if _, err := hex.DecodeString(raw); err == nil {
			return strings.ToLower(raw), nil
		}
	}
	return emptyValue, errfmt.Errorf("unsupported public key format")
}

func shortHex(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}

// ecdsaPublicKeyCoordinatesHex encodes an ECDSA public key as lowercase hex of X followed by Y.
// The encoding uses the uncompressed SEC 1 representation, whose coordinates are padded to the curve size.
func ecdsaPublicKeyCoordinatesHex(pub *ecdsa.PublicKey) (string, bool) {
	if pub == nil {
		return "", false
	}
	encoded, err := pub.Bytes()
	if err != nil || len(encoded) < 1 || encoded[0] != 0x04 || (len(encoded)-1)%2 != 0 {
		return "", false
	}
	return hex.EncodeToString(encoded[1:]), true
}

const trustedPublicKeyHexLength = 128

func appendTrustedPublicKey(keys []string, seen map[string]struct{}, k string) []string {
	k = strings.ToLower(strings.TrimSpace(k))
	if len(k) == trustedPublicKeyHexLength {
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}
	return keys
}

type trustedPublicKeyCollector struct {
	keys []string
	seen map[string]struct{}
}

func newTrustedPublicKeyCollector() *trustedPublicKeyCollector {
	return &trustedPublicKeyCollector{seen: make(map[string]struct{})}
}

func (c *trustedPublicKeyCollector) add(k string) {
	c.keys = appendTrustedPublicKey(c.keys, c.seen, k)
}
