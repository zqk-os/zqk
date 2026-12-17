package testkit

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	testHarnessKeyID       = "KEY-TEST-HARNESS"
	testHarnessAccountID   = "ACC-TEST-HARNESS"
	testHarnessKeyRandLen  = 16
	testHarnessKeyFileExt  = ".yaml"
	testHarnessActiveState = "active"
)

var (
	harnessKeyMu    sync.Mutex
	harnessKeyCache = make(map[string]string)
)

// EnsureTestHarnessAPIKey mints and persists an ephemeral cryptographically random
// API key for testRoot under its keystore directory, caching the token per
// canonical testRoot so parallel subtests reuse the same issued key without races.
func EnsureTestHarnessAPIKey(testRoot string) (string, error) {
	trimmed := strings.TrimSpace(testRoot)
	if trimmed == "" {
		return "", fmt.Errorf("testkit: testRoot must not be empty")
	}
	canon := canonicalHarnessRoot(trimmed)

	harnessKeyMu.Lock()
	defer harnessKeyMu.Unlock()

	keystoreDir := paths.KeystoreDirPath(canon)
	keyPath := filepath.Join(keystoreDir, testHarnessKeyID+testHarnessKeyFileExt)

	rawKey, cached := harnessKeyCache[canon]
	if cached && fileutil.IsRegularFile(keyPath) {
		return rawKey, nil
	}
	if !cached {
		var rnd [testHarnessKeyRandLen]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return "", fmt.Errorf("testkit: generate harness API key: %w", err)
		}
		rawKey = authcred.APIKeyPrefix + hex.EncodeToString(rnd[:])
	}

	if err := fileutil.EnsureDir(keystoreDir); err != nil {
		return "", fmt.Errorf("testkit: ensure keystore dir %s: %w", keystoreDir, err)
	}

	body := fmt.Sprintf(
		"id: %s\nkey_type: api_key\naccount_id: %s\ncredential_hash: %s\nrevoked: false\nstatus: %s\n",
		testHarnessKeyID,
		testHarnessAccountID,
		authcred.HashAPIKey(rawKey),
		testHarnessActiveState,
	)
	if err := fileutil.WriteSecureFile(keyPath, []byte(body)); err != nil {
		return "", fmt.Errorf("testkit: write harness keystore entry %s: %w", keyPath, err)
	}

	authcred.InvalidateKeystore(canon)
	if canon != trimmed {
		authcred.InvalidateKeystore(trimmed)
	}
	harnessKeyCache[canon] = rawKey
	return rawKey, nil
}

// SubprocessEnvWithHarnessKey returns an isolated subprocess environment rooted at
// testRoot with an ephemeral keystore-backed API key (never TEST_BYPASS_AUTH=1 or
// bare ACC-* tokens) and inherited session/auth overrides stripped.
func SubprocessEnvWithHarnessKey(testRoot string, extras ...string) []string {
	env := zqkenv.SubprocessEnvironWithTestRootAndExtras(testRoot, extras...)
	stripped := stripHarnessAuthAndSessionEnv(env)

	rawKey, err := EnsureTestHarnessAPIKey(testRoot)
	if err != nil || rawKey == "" {
		return stripped
	}

	defaultAPIKey := zqkenv.DefaultBrandKey("API_KEY")
	adminAPIKey := zqkenv.AdminBrandKey("API_KEY")
	brandAPIKey := zqkenv.APIKey().Name()

	stripped = append(stripped, defaultAPIKey+"="+rawKey, adminAPIKey+"="+rawKey)
	if brandAPIKey != "" && brandAPIKey != defaultAPIKey && brandAPIKey != adminAPIKey {
		stripped = append(stripped, brandAPIKey+"="+rawKey)
	}
	return stripped
}

func canonicalHarnessRoot(testRoot string) string {
	abs, err := filepath.Abs(testRoot)
	if err != nil {
		abs = filepath.Clean(testRoot)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

func stripHarnessAuthAndSessionEnv(env []string) []string {
	prefixes := harnessStripPrefixes()
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if hasAnyPrefix(entry, prefixes) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func harnessStripPrefixes() []string {
	suffixes := []string{
		"API_KEY",
		"ADMIN_API_KEY",
		"TEST_BYPASS_AUTH",
		"ADMIN_TEST_BYPASS_AUTH",
		"SESSION_ID",
		"ADMIN_SESSION_ID",
	}
	seen := make(map[string]struct{})
	var prefixes []string
	addKey := func(key string) {
		if key == "" {
			return
		}
		p := key + "="
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		prefixes = append(prefixes, p)
	}

	curBrand := brand.EnvPrefix()
	for _, sfx := range suffixes {
		addKey(zqkenv.DefaultBrandKey(sfx))
		addKey(zqkenv.AdminBrandKey(sfx))
		if curBrand != "" && curBrand != brand.DefaultEnvPrefix {
			addKey(curBrand + "_" + sfx)
		}
	}
	addKey(zqkenv.APIKey().Name())
	addKey(zqkenv.TestBypassAuth().Name())
	addKey(zqkenv.SessionID().Name())
	return prefixes
}

func hasAnyPrefix(entry string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(entry, p) {
			return true
		}
	}
	return false
}
