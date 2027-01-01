package secretstore

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	vaultVersion   = 1
	vaultFileName  = "vault.enc"
	vaultSaltSize  = 16
	vaultNonceSize = 12
	argonTime      = 1
	argonMemoryKiB = 64 * 1024
	argonThreads   = 4
	argonKeyLen    = 32
)

type vaultEnvelope struct {
	Version    int    `json:"version"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// EncryptedVault is a local file-backed Store encrypted with Argon2id key
// derivation and AES-256-GCM authenticated encryption.
type EncryptedVault struct {
	mu         sync.Mutex
	path       string
	passphrase string
}

// DefaultVaultPath returns the OS user-config path for the encrypted vault
// outside any git repository (e.g. ~/.config/zqk/vault.enc).
func DefaultVaultPath() (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(cfgDir, brand.NamespacePrefix(), vaultFileName), nil
}

// NewEncryptedVault constructs an EncryptedVault at path protected by passphrase.
// It fails closed if passphrase is empty.
func NewEncryptedVault(path, passphrase string) (*EncryptedVault, error) {
	if passphrase == "" {
		return nil, ErrVaultLocked
	}
	if path == "" {
		resolved, err := DefaultVaultPath()
		if err != nil {
			return nil, err
		}
		path = resolved
	}
	return &EncryptedVault{
		path:       filepath.Clean(path),
		passphrase: passphrase,
	}, nil
}

// Path returns the filesystem path of the encrypted vault file.
func (v *EncryptedVault) Path() string {
	return v.path
}

// Get decrypts the vault and returns the secret stored at key.
func (v *EncryptedVault) Get(_ context.Context, key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	var val string
	err := v.withSecrets(false, func(secrets map[string]string) error {
		v, ok := secrets[key]
		if !ok {
			return WrapError("get", key, ErrSecretNotFound, ErrSecretNotFound)
		}
		val = v
		return nil
	})
	return val, err
}

// Set decrypts (or initializes) the vault, stores val under key, and atomically
// writes the re-encrypted vault with 0600 permissions.
func (v *EncryptedVault) Set(_ context.Context, key, val string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	err := v.withSecrets(true, func(secrets map[string]string) error {
		secrets[key] = val
		return nil
	})
	if err != nil {
		return WrapError("set", key, err, errors.Unwrap(err), val, v.passphrase)
	}
	return nil
}

// Delete removes key from the encrypted vault.
func (v *EncryptedVault) Delete(_ context.Context, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	return v.withSecrets(true, func(secrets map[string]string) error {
		if _, ok := secrets[key]; !ok {
			return WrapError("delete", key, ErrSecretNotFound, ErrSecretNotFound)
		}
		delete(secrets, key)
		return nil
	})
}

// List returns sorted keys in the encrypted vault matching prefix.
func (v *EncryptedVault) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	err := v.withSecrets(false, func(secrets map[string]string) error {
		out = make([]string, 0)
		for k := range secrets {
			if prefix == "" || strings.HasPrefix(k, prefix) {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return nil
	})
	return out, err
}

func (v *EncryptedVault) withSecrets(save bool, fn func(map[string]string) error) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	secrets, err := v.loadLocked()
	if err != nil {
		return err
	}
	if err := fn(secrets); err != nil {
		return err
	}
	if save {
		return v.saveLocked(secrets)
	}
	return nil
}

func (v *EncryptedVault) loadLocked() (map[string]string, error) {
	raw, err := fileutil.ReadFile(v.path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return make(map[string]string), nil
		}
		return nil, WrapError("load", v.path, err, nil, v.passphrase)
	}
	if len(raw) == 0 {
		return make(map[string]string), nil
	}
	var env vaultEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, WrapError("load", v.path, err, ErrVaultLocked, v.passphrase)
	}
	if env.Version != vaultVersion {
		return nil, WrapError("load", v.path, fmt.Errorf("unsupported vault version %d", env.Version), ErrVaultLocked)
	}
	plaintext, err := decryptEnvelope(env, v.passphrase)
	if err != nil {
		return nil, WrapError("load", v.path, err, ErrVaultLocked, v.passphrase)
	}
	var secrets map[string]string
	if err := json.Unmarshal(plaintext, &secrets); err != nil {
		return nil, WrapError("load", v.path, err, ErrVaultLocked, v.passphrase)
	}
	if secrets == nil {
		secrets = make(map[string]string)
	}
	return secrets, nil
}

func (v *EncryptedVault) saveLocked(secrets map[string]string) error {
	plaintext, err := json.Marshal(secrets)
	if err != nil {
		return err
	}
	env, err := encryptEnvelope(plaintext, v.passphrase)
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	if err := fileutil.MkdirAll(filepath.Dir(v.path), paths.DirPerm700); err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(v.path, encoded, paths.FilePerm600)
}

func deriveVaultKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyLen)
}

func encryptEnvelope(plaintext []byte, passphrase string) (vaultEnvelope, error) {
	salt := make([]byte, vaultSaltSize)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return vaultEnvelope{}, err
	}
	nonce := make([]byte, vaultNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return vaultEnvelope{}, err
	}
	key := deriveVaultKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return vaultEnvelope{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return vaultEnvelope{}, err
	}
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)
	return vaultEnvelope{
		Version:    vaultVersion,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}, nil
}

func decryptEnvelope(env vaultEnvelope, passphrase string) ([]byte, error) {
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil {
		return nil, err
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, err
	}
	key := deriveVaultKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, nonce, ciphertext, nil)
}
