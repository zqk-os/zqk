package secretstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
)

type fakeCmdCall struct {
	stdin string
	name  string
	args  []string
}

type fakeCmdRunner struct {
	fn    func(ctx context.Context, stdin, name string, args ...string) (string, string, error)
	calls []fakeCmdCall
}

func (f *fakeCmdRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, fakeCmdCall{
		stdin: stdin,
		name:  name,
		args:  append([]string(nil), args...),
	})
	return f.fn(ctx, stdin, name, args...)
}

func TestKeyNormalizationAndValidation(t *testing.T) {
	key, err := FormatKey("proj-1", "bridge", "discord/bot_token")
	require.NoError(t, err)
	assert.Equal(t, "zqk/proj-1/bridge/discord/bot_token", key)

	parts, err := ParseKey(key)
	require.NoError(t, err)
	assert.Equal(t, KeyParts{
		ProjectID: "proj-1",
		Namespace: "bridge",
		Name:      "discord/bot_token",
	}, parts)

	normRel, err := NormalizeKey("proj-1", "bridge/discord/bot_token")
	require.NoError(t, err)
	assert.Equal(t, "zqk/proj-1/bridge/discord/bot_token", normRel)

	normAbs, err := NormalizeKey("proj-1", "zqk/proj-1/pki/ca_key")
	require.NoError(t, err)
	assert.Equal(t, "zqk/proj-1/pki/ca_key", normAbs)

	invalidKeys := []string{
		"",
		"  zqk/proj-1/bridge/token",
		"zqk/proj-1/bridge",
		"zqk/other-proj/bridge/token",
		"zqk/proj-1/../token",
		"zqk/proj-1/bridge/..",
		"bridge",
	}
	for _, bad := range invalidKeys {
		_, err := NormalizeKey("proj-1", bad)
		require.ErrorIs(t, err, ErrInvalidKey, "expected ErrInvalidKey for %q", bad)
	}

	pref, err := NormalizePrefix("proj-1", "")
	require.NoError(t, err)
	assert.Equal(t, "zqk/proj-1/", pref)

	pref, err = NormalizePrefix("proj-1", "bridge/")
	require.NoError(t, err)
	assert.Equal(t, "zqk/proj-1/bridge/", pref)

	_, err = NormalizePrefix("proj-1", "zqk/other-proj/bridge/")
	require.ErrorIs(t, err, ErrInvalidKey)
}

func TestSecretValueAndErrorRedaction(t *testing.T) {
	raw := "super-secret-discord-token-12345"
	sv := NewSecretValue(raw)

	assert.Equal(t, raw, sv.Expose())
	assert.False(t, sv.IsEmpty())
	assert.Equal(t, RedactedPlaceholder, sv.String())
	assert.Equal(t, RedactedPlaceholder, sv.GoString())
	assert.Equal(t, "val="+RedactedPlaceholder, fmt.Sprintf("val=%s", sv))
	assert.Equal(t, RedactedPlaceholder, fmt.Sprintf("%v", sv))
	assert.Equal(t, RedactedPlaceholder, fmt.Sprintf("%#v", sv))

	txt, err := sv.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, RedactedPlaceholder, string(txt))

	js, err := sv.MarshalJSON()
	require.NoError(t, err)
	var decoded string
	require.NoError(t, json.Unmarshal(js, &decoded))
	assert.Equal(t, RedactedPlaceholder, decoded)

	wrapped := WrapError("set", "zqk/p1/bridge/token", fmt.Errorf("cli failed with %s", raw), ErrBackendUnavailable, raw)
	require.ErrorIs(t, wrapped, ErrBackendUnavailable)
	assert.NotContains(t, wrapped.Error(), raw)
	assert.Contains(t, wrapped.Error(), RedactedPlaceholder)
}

func TestMemoryStoreAndProjectScope(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryStore()
	scoped, err := WithProjectScope(mem, "proj-alpha")
	require.NoError(t, err)

	require.NoError(t, scoped.Set(ctx, "bridge/discord/bot_token", "tok-1"))
	require.NoError(t, scoped.Set(ctx, "pki/ca/key", "pem-1"))

	val, err := scoped.Get(ctx, "bridge/discord/bot_token")
	require.NoError(t, err)
	assert.Equal(t, "tok-1", val)

	keys, err := scoped.List(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []string{
		"zqk/proj-alpha/bridge/discord/bot_token",
		"zqk/proj-alpha/pki/ca/key",
	}, keys)

	// Cross-project key is rejected by ProjectScopedStore.
	_, err = scoped.Get(ctx, "zqk/proj-beta/bridge/discord/bot_token")
	require.ErrorIs(t, err, ErrInvalidKey)

	require.NoError(t, scoped.Delete(ctx, "bridge/discord/bot_token"))
	_, err = scoped.Get(ctx, "bridge/discord/bot_token")
	require.ErrorIs(t, err, ErrSecretNotFound)
}

func TestEncryptedVaultRoundTripAndWrongPassphrase(t *testing.T) {
	ctx := context.Background()
	vaultPath := filepath.Join(t.TempDir(), "nested", "vault.enc")

	// Fail closed on empty passphrase.
	_, err := NewEncryptedVault(vaultPath, "")
	require.ErrorIs(t, err, ErrVaultLocked)

	vault, err := NewEncryptedVault(vaultPath, "correct-horse-battery-staple")
	require.NoError(t, err)

	key1 := "zqk/proj-1/bridge/discord/bot_token"
	key2 := "zqk/proj-1/pki/ca/private_key"
	require.NoError(t, vault.Set(ctx, key1, "discord-secret-xyz"))
	require.NoError(t, vault.Set(ctx, key2, "ca-pem-abc"))

	info, err := os.Stat(vaultPath)
	require.NoError(t, err)
	assert.Equal(t, paths.FilePerm600, info.Mode().Perm())

	// Re-open with same passphrase and verify round-trip.
	reopened, err := NewEncryptedVault(vaultPath, "correct-horse-battery-staple")
	require.NoError(t, err)

	got, err := reopened.Get(ctx, key1)
	require.NoError(t, err)
	assert.Equal(t, "discord-secret-xyz", got)

	listed, err := reopened.List(ctx, "zqk/proj-1/")
	require.NoError(t, err)
	assert.Equal(t, []string{key1, key2}, listed)

	// Wrong passphrase must fail closed with ErrVaultLocked.
	wrong, err := NewEncryptedVault(vaultPath, "wrong-passphrase")
	require.NoError(t, err)
	_, err = wrong.Get(ctx, key1)
	require.ErrorIs(t, err, ErrVaultLocked)

	// Delete and verify removal.
	require.NoError(t, reopened.Delete(ctx, key1))
	_, err = reopened.Get(ctx, key1)
	require.ErrorIs(t, err, ErrSecretNotFound)

	// Concurrent reads/writes remain race-free.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("secretstore-vault-concurrency-test", "verify concurrent vault access").StartSimple(func() {
			defer wg.Done()
			k := fmt.Sprintf("zqk/proj-1/worker/k-%d", idx)
			_ = reopened.Set(ctx, k, fmt.Sprintf("v-%d", idx))
			_, _ = reopened.Get(ctx, k)
		})
	}
	wg.Wait()
}

func TestDarwinKeychainStore(t *testing.T) {
	ctx := context.Background()
	const secretVal = "darwin-secret-999"
	const key = "zqk/proj-1/bridge/discord/bot_token"

	runner := &fakeCmdRunner{
		fn: func(_ context.Context, _ string, name string, args ...string) (string, string, error) {
			assert.Equal(t, "security", name)
			switch args[0] {
			case "add-generic-password":
				return "", "keychain error containing " + secretVal, errors.New("exit status 1")
			case "find-generic-password":
				return secretVal + "\n", "", nil
			case "delete-generic-password":
				return "", "SecKeychainSearchCopyNext: The specified item could not be found in the keychain.", errors.New("exit status 44")
			case "dump-keychain":
				return strings.Join([]string{
					`keychain: "/Users/test/Library/Keychains/login.keychain-db"`,
					`class: "genp"`,
					`attributes:`,
					`    "acct"<blob>="zqk/proj-1/bridge/discord/bot_token"`,
					`    "svce"<blob>="zqk.secretstore"`,
					`class: "genp"`,
					`attributes:`,
					`    "acct"<blob>="unrelated-account"`,
					`    "svce"<blob>="other.service"`,
				}, "\n"), "", nil
			default:
				return "", "", fmt.Errorf("unexpected command %v", args)
			}
		},
	}

	store := NewDarwinKeychainStoreWithRunner(ServiceName, runner)

	// Set error must redact secret value.
	err := store.Set(ctx, key, secretVal)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secretVal)
	assert.Contains(t, err.Error(), RedactedPlaceholder)

	// Get trims trailing newline.
	got, err := store.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, secretVal, got)

	// Delete maps exit 44 / not found to ErrSecretNotFound.
	err = store.Delete(ctx, key)
	require.ErrorIs(t, err, ErrSecretNotFound)

	// List parses dump-keychain for our service only.
	keys, err := store.List(ctx, "zqk/proj-1/")
	require.NoError(t, err)
	assert.Equal(t, []string{key}, keys)
}

func TestLinuxSecretToolStore(t *testing.T) {
	ctx := context.Background()
	const secretVal = "linux-secret-777"
	const key = "zqk/proj-1/bridge/discord/bot_token"

	runner := &fakeCmdRunner{
		fn: func(_ context.Context, stdin, name string, args ...string) (string, string, error) {
			assert.Equal(t, "secret-tool", name)
			switch args[0] {
			case "store":
				// Secret must arrive via stdin, never in CLI args.
				assert.Equal(t, secretVal, stdin)
				for _, a := range args {
					assert.NotContains(t, a, secretVal)
				}
				return "", "", nil
			case "lookup":
				return secretVal + "\n", "", nil
			case "clear":
				return "", "", nil
			case "search":
				return strings.Join([]string{
					"[/org/freedesktop/secrets/collection/login/1]",
					"label = " + key,
					"attribute.service = zqk.secretstore",
					"attribute.key = " + key,
					"[/org/freedesktop/secrets/collection/login/2]",
					"attribute.key = zqk/proj-2/other/item",
				}, "\n"), "", nil
			default:
				return "", "", fmt.Errorf("unexpected command %v", args)
			}
		},
	}

	store := NewLinuxSecretToolStoreWithRunner(ServiceName, runner)
	require.NoError(t, store.Set(ctx, key, secretVal))

	got, err := store.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, secretVal, got)

	keys, err := store.List(ctx, "zqk/proj-1/")
	require.NoError(t, err)
	assert.Equal(t, []string{key}, keys)

	require.NoError(t, store.Delete(ctx, key))
}

func TestResolveBackendAndResolveSecretPrecedence(t *testing.T) {
	ctx := context.Background()

	// Darwin selects DarwinKeychainStore when security is available.
	darwinStore, err := ResolveBackend(BackendConfig{
		GOOS:     "darwin",
		LookPath: func(file string) (string, error) { return "/usr/bin/" + file, nil },
	})
	require.NoError(t, err)
	assert.IsType(t, &DarwinKeychainStore{}, darwinStore)

	// Linux selects LinuxSecretToolStore when secret-tool + DBUS_SESSION_BUS_ADDRESS exist.
	linuxStore, err := ResolveBackend(BackendConfig{
		GOOS:      "linux",
		LookPath:  func(file string) (string, error) { return "/usr/bin/" + file, nil },
		LookupEnv: func(k string) (string, bool) { return "/run/user/1000/bus", k == "DBUS_SESSION_BUS_ADDRESS" },
	})
	require.NoError(t, err)
	assert.IsType(t, &LinuxSecretToolStore{}, linuxStore)

	// Headless linux without D-Bus falls back to EncryptedVault (and fails closed without passphrase).
	_, err = ResolveBackend(BackendConfig{
		GOOS:      "linux",
		LookPath:  func(file string) (string, error) { return "", errors.New("not found") },
		LookupEnv: func(string) (string, bool) { return "", false },
		VaultPath: filepath.Join(t.TempDir(), "vault.enc"),
	})
	require.ErrorIs(t, err, ErrVaultLocked)

	vaultStore, err := ResolveBackend(BackendConfig{
		GOOS:       "linux",
		LookPath:   func(file string) (string, error) { return "", errors.New("not found") },
		LookupEnv:  func(string) (string, bool) { return "", false },
		VaultPath:  filepath.Join(t.TempDir(), "vault.enc"),
		Passphrase: "test-vault-passphrase",
		ProjectID:  "proj-1",
	})
	require.NoError(t, err)
	assert.IsType(t, &ProjectScopedStore{}, vaultStore)

	// ResolveSecret precedence: Store -> envVar -> ErrSecretNotFound.
	mem := NewMemoryStore()
	const key = "zqk/proj-1/bridge/discord/bot_token"
	const envName = "ZQK_TEST_DISCORD_BOT_TOKEN_377"
	t.Setenv(envName, "from-env")

	// Missing in store -> falls back to env.
	sv, err := ResolveSecret(ctx, mem, key, envName)
	require.NoError(t, err)
	assert.Equal(t, "from-env", sv.Expose())

	// Present in store -> store wins over env.
	require.NoError(t, mem.Set(ctx, key, "from-store"))
	sv, err = ResolveSecret(ctx, mem, key, envName)
	require.NoError(t, err)
	assert.Equal(t, "from-store", sv.Expose())

	// Missing in both -> ErrSecretNotFound.
	_, err = ResolveSecret(ctx, mem, "zqk/proj-1/bridge/discord/missing", "ZQK_UNSET_VAR_377")
	require.ErrorIs(t, err, ErrSecretNotFound)
}
