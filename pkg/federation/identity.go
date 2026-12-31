package federation

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// KernelIDPrefix is the canonical prefix for kernel identifiers.
	KernelIDPrefix = "KER"
	// PublicKeyPrefix is the canonical prefix for public keys in the mesh.
	PublicKeyPrefix = "PUB"
)

// IdentityManager manages the local kernel's identity and credentials.
type IdentityManager struct {
	projectRoot string
}

// ResolveKernelID returns the unique identifier for a project root's local kernel.
func ResolveKernelID(projectRoot string) (string, error) {
	return NewIdentityManager(projectRoot).GetKernelID()
}

// NewIdentityManager creates a new IdentityManager.
func NewIdentityManager(projectRoot string) *IdentityManager {
	return &IdentityManager{
		projectRoot: projectRoot,
	}
}

// GetKernelID returns the unique identifier for the local kernel.
// It is derived from the project root hash to ensure it's stable and unique per installation.
func (m *IdentityManager) GetKernelID() (string, error) {
	absRoot, err := filepath.Abs(m.projectRoot)
	if err != nil {
		return "", errfmt.Newf("failed to get absolute project root").Wrap(err)
	}

	// Simple deterministic ID based on project root hash
	hash := sha256.Sum256([]byte(absRoot))
	shortHash := fmt.Sprintf("%x", hash)[:12]

	return fmt.Sprintf("%s-%s-%s",
		KernelIDPrefix,
		strings.ToUpper(brand.NamespacePrefix()),
		strings.ToUpper(shortHash)), nil
}

// GetPublicKey returns the Ed25519 public key for the local kernel.
// When projectRoot is set, it loads or generates and persists an Ed25519 keypair
// under .zqk/keys/ rather than synthesizing a placeholder from the hostname.
func (m *IdentityManager) GetPublicKey() (string, error) {
	if strings.TrimSpace(m.projectRoot) != "" {
		absRoot, err := filepath.Abs(m.projectRoot)
		if err != nil {
			return "", errfmt.Newf("failed to resolve project root for public key").Wrap(err)
		}
		pubPath := filepath.Join(absRoot, paths.ProjectDataDir, "keys", "federation_ed25519.pub")
		if raw, readErr := fileutil.ReadFile(pubPath); readErr == nil {
			if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, PublicKeyPrefix+"-") {
				return trimmed, nil
			}
		}
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return "", errfmt.Newf("failed to generate federation Ed25519 keypair").Wrap(genErr)
		}
		encodedPub := fmt.Sprintf("%s-ED25519-%s", PublicKeyPrefix, base64.RawURLEncoding.EncodeToString(pub))
		privPath := filepath.Join(absRoot, paths.ProjectDataDir, "keys", "federation_ed25519.key")
		if mkErr := fileutil.MkdirAll(filepath.Dir(pubPath), paths.DirPerm700); mkErr != nil {
			return "", errfmt.Newf("failed to create federation key directory").Wrap(mkErr)
		}
		if wErr := fileutil.WriteSecureFile(privPath, []byte(base64.RawURLEncoding.EncodeToString(priv)+"\n")); wErr != nil {
			return "", errfmt.Newf("failed to persist federation private key").Wrap(wErr)
		}
		if wErr := fileutil.WriteFile(pubPath, []byte(encodedPub+"\n"), paths.FilePerm644); wErr != nil {
			return "", errfmt.Newf("failed to persist federation public key").Wrap(wErr)
		}
		return encodedPub, nil
	}

	pub, _, genErr := ed25519.GenerateKey(rand.Reader)
	if genErr != nil {
		return "", errfmt.Newf("failed to generate ephemeral federation Ed25519 key").Wrap(genErr)
	}
	return fmt.Sprintf("%s-ED25519-%s", PublicKeyPrefix, base64.RawURLEncoding.EncodeToString(pub)), nil
}

// Global provider for dependency injection
var (
	globalIdentityManagerMu       sync.RWMutex
	globalIdentityManagerProvider = func() *IdentityManager {
		return NewIdentityManager("")
	}
)

// RegisterIdentityManagerProvider registers a custom provider.
func RegisterIdentityManagerProvider(p func() *IdentityManager) {
	globalIdentityManagerMu.Lock()
	defer globalIdentityManagerMu.Unlock()
	globalIdentityManagerProvider = p
}

// GetIdentityManager returns an IdentityManager via the registered provider.
func GetIdentityManager() *IdentityManager {
	globalIdentityManagerMu.RLock()
	p := globalIdentityManagerProvider
	globalIdentityManagerMu.RUnlock()
	if p == nil {
		return NewIdentityManager("")
	}
	return p()
}
