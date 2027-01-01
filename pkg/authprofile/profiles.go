// Package authprofile manages named cloud/provider authentication profiles
// (~/.zqk/profiles.yaml) and OAuth 2.0 PKCE / RFC 8628 Device Flow token
// acquisition backed by secretstore.Store (OS Keychain / encrypted vault).
//
// Security invariant: ~/.zqk/profiles.yaml stores ONLY non-secret metadata.
// Access tokens, refresh tokens, and ID tokens are persisted exclusively in
// secretstore.Store.
package authprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// ProfilesFileName is the non-secret profile metadata filename under ~/.zqk/.
	ProfilesFileName = "profiles.yaml"

	// ProfilesSchemaVersion is the current schema version for profiles.yaml.
	ProfilesSchemaVersion = 1

	secretProjectGlobal = "global"
	secretNamespaceAuth = "auth"
	secretProfilePrefix = "profile/"
)

var (
	// ErrInvalidProvider is returned when an unsupported provider name is given.
	ErrInvalidProvider = errors.New("invalid auth provider")

	// ErrInvalidProfileName is returned when a profile name violates naming rules.
	ErrInvalidProfileName = errors.New("invalid profile name")

	// ErrProfileNotFound is returned when a named profile does not exist.
	ErrProfileNotFound = errors.New("auth profile not found")
)

// Provider identifies a supported OAuth 2.0 / SSO identity provider.
type Provider string

const (
	ProviderGoogle    Provider = "google"
	ProviderGitHub    Provider = "github"
	ProviderMicrosoft Provider = "microsoft"
	ProviderSSO       Provider = "sso"
)

// ParseProvider validates and normalizes a provider string.
func ParseProvider(raw string) (Provider, error) {
	switch Provider(strings.ToLower(strings.TrimSpace(raw))) {
	case ProviderGoogle:
		return ProviderGoogle, nil
	case ProviderGitHub:
		return ProviderGitHub, nil
	case ProviderMicrosoft:
		return ProviderMicrosoft, nil
	case ProviderSSO:
		return ProviderSSO, nil
	default:
		return "", fmt.Errorf("%w %q: must be one of google, github, microsoft, sso", ErrInvalidProvider, raw)
	}
}

// ValidateProfileName checks that a profile name is non-empty and safe for
// use as both a YAML map key and a secretstore key segment.
func ValidateProfileName(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("%w: must be non-empty without surrounding whitespace", ErrInvalidProfileName)
	}
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\ \t\r\n") {
		return fmt.Errorf("%w %q: contains forbidden characters", ErrInvalidProfileName, name)
	}
	for _, r := range name {
		isValid := (r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.'
		if !isValid {
			return fmt.Errorf("%w %q: allowed characters are [a-zA-Z0-9._-]", ErrInvalidProfileName, name)
		}
	}
	return nil
}

// Profile holds non-secret metadata for a named authentication profile.
// Tokens are NEVER stored in this struct or serialized to profiles.yaml.
type Profile struct {
	Name           string    `yaml:"name" json:"name"`
	Provider       Provider  `yaml:"provider" json:"provider"`
	Issuer         string    `yaml:"issuer,omitempty" json:"issuer,omitempty"`
	Endpoint       string    `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	ClientID       string    `yaml:"client_id,omitempty" json:"client_id,omitempty"`
	Scopes         []string  `yaml:"scopes,omitempty" json:"scopes,omitempty"`
	KeychainKeyRef string    `yaml:"keychain_key_ref" json:"keychain_key_ref"`
	Subject        string    `yaml:"subject,omitempty" json:"subject,omitempty"`
	Email          string    `yaml:"email,omitempty" json:"email,omitempty"`
	ExpiresAt      time.Time `yaml:"expires_at,omitempty" json:"expires_at,omitempty"`
	UpdatedAt      time.Time `yaml:"updated_at,omitempty" json:"updated_at,omitempty"`
}

// ProfileStore represents the ~/.zqk/profiles.yaml file.
type ProfileStore struct {
	Version  int                `yaml:"version" json:"version"`
	Active   string             `yaml:"active,omitempty" json:"active,omitempty"`
	Profiles map[string]Profile `yaml:"profiles" json:"profiles"`
}

// TokenBundle holds sensitive OAuth credentials stored exclusively in secretstore.Store.
type TokenBundle struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	IDToken      string    `json:"id_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	Scope        string    `json:"scope,omitempty"`
}

// KeychainKeyRef returns the canonical secretstore key for a profile's tokens.
func KeychainKeyRef(profileName string) (string, error) {
	if err := ValidateProfileName(profileName); err != nil {
		return "", err
	}
	return secretstore.FormatKey(secretProjectGlobal, secretNamespaceAuth, secretProfilePrefix+profileName)
}

// DefaultProfilesPath returns ~/.zqk/profiles.yaml using fileutil.UserHomeDir.
func DefaultProfilesPath() (string, error) {
	home, err := fileutil.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	return filepath.Join(home, paths.ProjectDataDir, ProfilesFileName), nil
}

// LoadProfiles reads and parses a profiles.yaml file. If the file does not
// exist, an initialized empty ProfileStore is returned without error.
func LoadProfiles(path string) (*ProfileStore, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &ProfileStore{
				Version:  ProfilesSchemaVersion,
				Profiles: make(map[string]Profile),
			}, nil
		}
		return nil, fmt.Errorf("read profiles file %s: %w", path, err)
	}

	var store ProfileStore
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := yaml.Unmarshal(data, &store); err != nil {
			return nil, fmt.Errorf("parse profiles file %s: %w", path, err)
		}
	}
	if store.Version == 0 {
		store.Version = ProfilesSchemaVersion
	}
	if store.Profiles == nil {
		store.Profiles = make(map[string]Profile)
	}
	return &store, nil
}

// SaveProfiles atomically writes the non-secret ProfileStore to path with 0600 permissions.
func SaveProfiles(path string, store *ProfileStore) error {
	if store == nil {
		return errors.New("profile store must not be nil")
	}
	if store.Version == 0 {
		store.Version = ProfilesSchemaVersion
	}
	if store.Profiles == nil {
		store.Profiles = make(map[string]Profile)
	}

	dir := filepath.Dir(path)
	if err := fileutil.MkdirAll(dir, paths.DirPerm700); err != nil {
		return fmt.Errorf("create profiles directory %s: %w", dir, err)
	}

	encoded, err := yaml.Marshal(store)
	if err != nil {
		return fmt.Errorf("marshal profiles yaml: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".profiles-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("create temp profiles file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(paths.FilePerm600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp profiles file: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp profiles file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp profiles file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename profiles file %s: %w", path, err)
	}
	cleanup = false
	return nil
}

// SortedProfiles returns profiles ordered deterministically by profile name.
func (s *ProfileStore) SortedProfiles() []Profile {
	if s == nil || len(s.Profiles) == 0 {
		return nil
	}
	names := make([]string, 0, len(s.Profiles))
	for name := range s.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Profile, 0, len(names))
	for _, name := range names {
		out = append(out, s.Profiles[name])
	}
	return out
}

// SaveTokenBundle persists a profile's TokenBundle directly in secretstore.Store
// and returns the canonical keychain key reference.
func SaveTokenBundle(ctx context.Context, store secretstore.Store, profileName string, bundle TokenBundle) (string, error) {
	if store == nil {
		return "", secretstore.ErrBackendUnavailable
	}
	if err := strutil.ErrorOnBlank(bundle.AccessToken, "access_token must not be empty"); err != nil {
		return "", err
	}
	keyRef, err := KeychainKeyRef(profileName)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(bundle) //nolint:gosec // G117: TokenBundle is intentionally serialized for OS Keychain SecretStore persistence
	if err != nil {
		return "", fmt.Errorf("marshal token bundle: %w", err)
	}
	if err := store.Set(ctx, keyRef, string(payload)); err != nil {
		return "", secretstore.WrapError("set", keyRef, err, nil, bundle.AccessToken, bundle.RefreshToken, bundle.IDToken)
	}
	return keyRef, nil
}

// LoadTokenBundle retrieves a profile's TokenBundle from secretstore.Store.
func LoadTokenBundle(ctx context.Context, store secretstore.Store, profileName string) (TokenBundle, error) {
	if store == nil {
		return TokenBundle{}, secretstore.ErrBackendUnavailable
	}
	keyRef, err := KeychainKeyRef(profileName)
	if err != nil {
		return TokenBundle{}, err
	}
	raw, err := store.Get(ctx, keyRef)
	if err != nil {
		return TokenBundle{}, err
	}
	var bundle TokenBundle
	if err := json.Unmarshal([]byte(raw), &bundle); err != nil {
		return TokenBundle{}, fmt.Errorf("parse token bundle for %q: %w", profileName, err)
	}
	return bundle, nil
}

// DeleteTokenBundle removes a profile's TokenBundle from secretstore.Store.
func DeleteTokenBundle(ctx context.Context, store secretstore.Store, profileName string) error {
	if store == nil {
		return secretstore.ErrBackendUnavailable
	}
	keyRef, err := KeychainKeyRef(profileName)
	if err != nil {
		return err
	}
	return store.Delete(ctx, keyRef)
}
