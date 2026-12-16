package guard

import (
	"crypto/ed25519"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	ed25519PrivateKeyHexLen = ed25519.PrivateKeySize * 2
	ed25519SeedHexLen       = ed25519.SeedSize * 2
)

// LoadEd25519PrivateKeyFile loads an Ed25519 private key from keyPath.
// Supported formats are:
//   - PKCS#8 PEM-encoded Ed25519 private key
//   - 128-character hex-encoded 64-byte Ed25519 private key
//   - 64-character hex-encoded 32-byte Ed25519 seed
//   - raw 64-byte Ed25519 private key
//
// It fails closed on empty paths, unreadable files, non-Ed25519 keys, or
// malformed/inconsistent key bytes without leaking secret key material in errors.
func LoadEd25519PrivateKeyFile(keyPath string) (ed25519.PrivateKey, error) {
	resolved := expandKeyPath(keyPath)
	if resolved == emptyValue {
		return nil, errfmt.Errorf("ed25519 private key path is required (pass --key or set %s)", zqkenv.ApproverKey().Name())
	}

	data, err := fileutil.ReadFile(resolved)
	if err != nil {
		return nil, errfmt.Newf("read ed25519 private key %s", resolved).Wrap(err)
	}

	return parseEd25519PrivateKeyBytes(data, resolved)
}

func parseEd25519PrivateKeyBytes(data []byte, source string) (ed25519.PrivateKey, error) {
	if block, _ := pem.Decode(data); block != nil {
		parsed, parseErr := x509.ParsePKCS8PrivateKey(block.Bytes)
		if parseErr != nil {
			return nil, errfmt.Newf("parse PKCS8 ed25519 private key %s", source).Wrap(parseErr)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, errfmt.Errorf("key %s is not an Ed25519 private key", source)
		}
		return priv, nil
	}

	trimmed := strings.TrimSpace(string(data))
	if len(trimmed) == ed25519PrivateKeyHexLen {
		raw, decErr := hex.DecodeString(trimmed)
		if decErr == nil && isConsistentEd25519PrivateKey(raw) {
			return ed25519.PrivateKey(raw), nil
		}
	}
	if len(trimmed) == ed25519SeedHexLen {
		seed, decErr := hex.DecodeString(trimmed)
		if decErr == nil && len(seed) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(seed), nil
		}
	}
	if isConsistentEd25519PrivateKey(data) {
		keyCopy := make(ed25519.PrivateKey, ed25519.PrivateKeySize)
		copy(keyCopy, data)
		return keyCopy, nil
	}

	return nil, errfmt.Errorf(
		"unsupported ed25519 private key format in %s (expected PKCS8 PEM, 128-char hex key, 64-char hex seed, or raw 64-byte key)",
		source,
	)
}

func isConsistentEd25519PrivateKey(raw []byte) bool {
	if len(raw) != ed25519.PrivateKeySize {
		return false
	}
	derived := ed25519.NewKeyFromSeed(raw[:ed25519.SeedSize])
	return subtle.ConstantTimeCompare(derived, raw) == 1
}
