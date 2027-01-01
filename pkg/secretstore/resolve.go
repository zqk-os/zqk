package secretstore

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
)

// BackendConfig controls automatic Store backend selection.
type BackendConfig struct {
	// GOOS overrides runtime.GOOS when non-empty (useful for testing).
	GOOS string
	// LookPath overrides exec.LookPath when non-nil (useful for testing).
	LookPath func(file string) (string, error)
	// LookupEnv overrides os.LookupEnv when non-nil (useful for testing).
	LookupEnv func(key string) (string, bool)
	// VaultPath overrides the default encrypted vault file path.
	VaultPath string
	// Passphrase unlocks the encrypted vault fallback when OS keychains are unavailable.
	Passphrase string
	// ProjectID optionally wraps the resolved Store in a ProjectScopedStore.
	ProjectID string
	// Runner overrides external CLI execution for OS keychain backends.
	Runner CmdRunner
}

// ResolveBackend selects an OS-native keychain backend when available
// (macOS `security`, Linux `secret-tool` with D-Bus session), otherwise
// falling back to EncryptedVault.
func ResolveBackend(cfg BackendConfig) (Store, error) {
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	lookPath := cfg.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	lookupEnv := cfg.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	var store Store
	switch goos {
	case "darwin":
		if _, err := lookPath(macOSSecurityCLI); err == nil {
			store = NewDarwinKeychainStoreWithRunner(ServiceName, cfg.Runner)
		}
	case "linux":
		if dbusAddr, ok := lookupEnv("DBUS_SESSION_BUS_ADDRESS"); ok && dbusAddr != "" {
			if _, err := lookPath(linuxSecretToolCLI); err == nil {
				store = NewLinuxSecretToolStoreWithRunner(ServiceName, cfg.Runner)
			}
		}
	}

	if store == nil {
		vault, err := NewEncryptedVault(cfg.VaultPath, cfg.Passphrase)
		if err != nil {
			return nil, err
		}
		store = vault
	}

	if cfg.ProjectID != "" {
		return WithProjectScope(store, cfg.ProjectID)
	}
	return store, nil
}

// ResolveSecret resolves a secret with precedence:
// 1. Store.Get(ctx, key)
// 2. Environment variable override (envVar) if non-empty and set
// 3. ErrSecretNotFound
func ResolveSecret(ctx context.Context, store Store, key, envVar string) (SecretValue, error) {
	if store != nil {
		val, err := store.Get(ctx, key)
		if err == nil && val != "" {
			return NewSecretValue(val), nil
		}
		if err != nil && !errors.Is(err, ErrSecretNotFound) {
			return SecretValue{}, err
		}
	}

	if envVar != "" {
		if val, ok := os.LookupEnv(envVar); ok && val != "" {
			return NewSecretValue(val), nil
		}
	}

	return SecretValue{}, WrapError("resolve", key, ErrSecretNotFound, ErrSecretNotFound)
}
