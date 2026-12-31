package qa

import (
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
	"path/filepath"
	"strings"

	pkgctx "github.com/zqk-os/zqk/pkg/context"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	p256CoordBytes       = 32
	p256RawPubKeyBytes   = p256CoordBytes * 2
	p256RawPubKeyHexLen  = p256RawPubKeyBytes * 2
	p256UncompressedFlag = 0x04
)

// Signer is the interface for signing QA reports.
type Signer interface {
	Sign(data []byte) (string, error)
	PublicKey() string
}

// AuditorSigner implements the Signer interface using ECDSA.
type AuditorSigner struct {
	privateKey *ecdsa.PrivateKey
}

const (
	AuditorKeyID     = "KEY-AUDITOR-001"
	AuditorAccountID = objects.DefaultSystemAccountID + "-auditor"
)

// DefaultAuditorPrivKeyPath returns the canonical path to the auditor private key on disk.
func DefaultAuditorPrivKeyPath(projectRoot string) string {
	if projectRoot == "" {
		return ""
	}
	return filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
}

// AuditorPrivateKeyPath is an alias for DefaultAuditorPrivKeyPath.
func AuditorPrivateKeyPath(projectRoot string) string {
	return DefaultAuditorPrivKeyPath(projectRoot)
}

// DefaultExternalAuditorPrivKeyPath returns the canonical external path (~/.config/zqk/auditor.priv)
// for storing the auditor private key outside the project root.
func DefaultExternalAuditorPrivKeyPath() (string, error) {
	home, err := fileutil.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		if err != nil {
			return "", fmt.Errorf("resolve user home directory: %w", err)
		}
		return "", fmt.Errorf("resolve user home directory: empty home path")
	}
	return filepath.Join(home, ".config", "zqk", "auditor.priv"), nil
}

// ResolveAuditorPrivKeyPath resolves the auditor private key path using the following precedence:
//  1. ZQK_TRAY_SIGNING_KEY environment variable (expanding leading ~/)
//  2. Project-local .zqk/keystore/auditor.priv if it exists on disk
//  3. External ~/.config/zqk/auditor.priv if it exists on disk
//  4. Project-local .zqk/keystore/auditor.priv (default fallback)
func ResolveAuditorPrivKeyPath(projectRoot string) string {
	if envKey := strings.TrimSpace(zqkenv.TraySigningKey().Get()); envKey != "" {
		if strings.HasPrefix(envKey, "~/") {
			if home, err := fileutil.UserHomeDir(); err == nil && home != "" {
				envKey = filepath.Join(home, strings.TrimPrefix(envKey, "~/"))
			}
		}
		if !filepath.IsAbs(envKey) && projectRoot != "" {
			envKey = filepath.Join(projectRoot, envKey)
		}
		return filepath.Clean(envKey)
	}

	localPath := DefaultAuditorPrivKeyPath(projectRoot)
	if localPath != "" && fileutil.IsRegularFile(localPath) {
		return localPath
	}

	if extPath, err := DefaultExternalAuditorPrivKeyPath(); err == nil && fileutil.IsRegularFile(extPath) {
		return extPath
	}

	return localPath
}

// NewAuditorSigner creates a new signer. It attempts to load the private key from the provided path,
// or generates a new one if missing.
func NewAuditorSigner(keyPath string) (*AuditorSigner, error) {
	if keyPath != "" {
		if data, err := fileutil.ReadFile(keyPath); err == nil {
			block, rest := pem.Decode(data)
			if len(rest) > 0 {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf("Warning: trailing data in QA key file %s\n", keyPath), nil).Log()
			}
			if block != nil && block.Type == "EC PRIVATE KEY" {
				priv, err := x509.ParseECPrivateKey(block.Bytes)
				if err == nil && priv.Curve == elliptic.P256() {
					return &AuditorSigner{privateKey: priv}, nil
				}
			}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	// Save new key if path provided
	if keyPath != "" {
		if err := fileutil.MkdirAll(filepath.Dir(keyPath), paths.DirPerm700); err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf("failed to create directory for QA key: %v\n", err), nil).Log()
		}
		der, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf("failed to marshal EC private key: %v\n", err), nil).Log()
		} else {
			block := &pem.Block{Type: "EC PRIVATE KEY", Bytes: der}
			if err := fileutil.WriteSecureFile(keyPath, pem.EncodeToMemory(block)); err != nil {
				logging.FluentEvent(logging.NewEventLogger(pkgctx.NewSystemContext())).Error(fmt.Sprintf("failed to write QA key file: %v\n", err), nil).Log()
			}
		}
	}

	return &AuditorSigner{privateKey: priv}, nil
}

// Sign signs the provided data and returns a hex-encoded signature.
func (s *AuditorSigner) Sign(data []byte) (string, error) {
	if s == nil || s.privateKey == nil {
		return "", fmt.Errorf("auditor signer is nil or uninitialized")
	}
	hash := sha256.Sum256(data)
	sig, err := ecdsa.SignASN1(rand.Reader, s.privateKey, hash[:])
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sig), nil
}

// PublicKey returns the hex-encoded public key.
func (s *AuditorSigner) PublicKey() string {
	if s == nil || s.privateKey == nil {
		return ""
	}
	pub := s.privateKey.PublicKey
	encoded, ok := ecdsaPublicKeyCoordinatesHex(&pub)
	if !ok {
		return ""
	}
	return encoded
}

// PrivateKey returns the underlying ECDSA private key.
func (s *AuditorSigner) PrivateKey() *ecdsa.PrivateKey {
	if s == nil {
		return nil
	}
	return s.privateKey
}

// GetAuditorPublicKeyHex retrieves the public key hex for verification without generating a new private key.
func GetAuditorPublicKeyHex(keyPath string) (string, error) {
	if keyPath == "" {
		return "", fmt.Errorf("auditor key path is required")
	}
	data, err := fileutil.ReadFile(keyPath)
	if err != nil {
		return "", fmt.Errorf("read auditor key file: %w", err)
	}
	block, rest := pem.Decode(data)
	_ = rest
	if block == nil {
		return "", fmt.Errorf("failed to decode PEM block from auditor key")
	}
	if block.Type == "PUBLIC KEY" {
		pubInterface, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("parse PKIX public key: %w", err)
		}
		if ecPub, ok := pubInterface.(*ecdsa.PublicKey); ok {
			if ecPub.Curve != elliptic.P256() {
				return "", fmt.Errorf("auditor public key must use P-256 curve")
			}
			encoded, ok := ecdsaPublicKeyCoordinatesHex(ecPub)
			if !ok {
				return "", fmt.Errorf("auditor public key has nil coordinates")
			}
			return encoded, nil
		}
		return "", fmt.Errorf("auditor public key is not ECDSA")
	}
	if block.Type == "EC PRIVATE KEY" {
		priv, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("parse EC private key: %w", err)
		}
		if priv.Curve != elliptic.P256() {
			return "", fmt.Errorf("auditor private key must use P-256 curve")
		}
		pub := priv.PublicKey
		encoded, ok := ecdsaPublicKeyCoordinatesHex(&pub)
		if !ok {
			return "", fmt.Errorf("auditor public key has nil coordinates")
		}
		return encoded, nil
	}
	return "", fmt.Errorf("unsupported PEM block type: %s", block.Type)
}

// QASuccess object kind.
const KindQASuccess = "qa_success"

// QAReport represents the signed audit finding.
type QAReport struct {
	ItemID        string `json:"item_id" yaml:"item_id"`
	Status        string `json:"status" yaml:"status"`
	Signature     string `json:"signature" yaml:"signature"`
	PublicKey     string `json:"public_key" yaml:"public_key"`
	EvidenceGrade string `json:"evidence_grade,omitempty" yaml:"evidence_grade,omitempty"`
}

// VerifySignature verifies that the given hex-encoded ASN.1 signature is valid
// for the given data bytes against a hex-encoded P-256 public key.
func VerifySignature(pubHex string, data []byte, sigHex string) error {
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

// VerifyQAReportSignature verifies that a QAReport's signature matches its ItemID and Status
// signed with the provided trusted public key hex.
func VerifyQAReportSignature(report QAReport, trustedPubHex string) error {
	data := []byte(report.ItemID + report.Status)
	if err := VerifySignature(trustedPubHex, data, report.Signature); err != nil {
		return fmt.Errorf("cryptographic signature verification failed for %s", report.ItemID)
	}
	return nil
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
