package testkit

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestEnsureTestHarnessAPIKey_MintsAndResolvesKey(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	key1, err := EnsureTestHarnessAPIKey(root)
	if err != nil {
		t.Fatalf("EnsureTestHarnessAPIKey: %v", err)
	}
	if !strings.HasPrefix(key1, authcred.APIKeyPrefix) || len(key1) <= len(authcred.APIKeyPrefix) {
		t.Fatalf("unexpected issued key format: %q", key1)
	}

	key2, err := EnsureTestHarnessAPIKey(root)
	if err != nil {
		t.Fatalf("EnsureTestHarnessAPIKey repeat: %v", err)
	}
	if key2 != key1 {
		t.Fatalf("expected cached key %q, got %q", key1, key2)
	}

	keyPath := filepath.Join(paths.KeystoreDirPath(canonicalHarnessRoot(root)), testHarnessKeyID+testHarnessKeyFileExt)
	if !fileutil.IsRegularFile(keyPath) {
		t.Fatalf("expected keystore file at %s", keyPath)
	}

	match, err := authcred.ResolveAPIKey(root, key1)
	if err != nil {
		t.Fatalf("ResolveAPIKey: %v", err)
	}
	if match.AccountID != testHarnessAccountID || match.KeyID != testHarnessKeyID {
		t.Fatalf("unexpected ResolveAPIKey match: %+v", match)
	}
}

func TestEnsureTestHarnessAPIKey_ParallelSubtestsShareKey(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const workers = 8
	keys := make([]string, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test_harness_auth", "parallel key lookup").StartSimple(func() {
			defer wg.Done()
			k, err := EnsureTestHarnessAPIKey(root)
			if err != nil {
				t.Errorf("worker %d: %v", idx, err)
				return
			}
			keys[idx] = k
		})
	}
	wg.Wait()

	for i := 1; i < workers; i++ {
		if keys[i] == "" || keys[i] != keys[0] {
			t.Fatalf("parallel workers mismatched keys: %v", keys)
		}
	}
}

func TestSubprocessEnvWithHarnessKey_StripsBypassAndSessionSetsKey(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.DefaultBrandKey("TEST_BYPASS_AUTH"), "1")
	t.Setenv(zqkenv.AdminBrandKey("TEST_BYPASS_AUTH"), "1")
	t.Setenv(zqkenv.DefaultBrandKey("SESSION_ID"), "ZS-parent-shell")
	t.Setenv(zqkenv.DefaultBrandKey("API_KEY"), "ACC-TEST-HARNESS")
	t.Setenv(zqkenv.AdminBrandKey("API_KEY"), "ACC-OTHER")

	env := SubprocessEnvWithHarnessKey(root, "GRAPH_ENABLED=")

	var defaultKey, adminKey string
	var sawGraphEmpty bool
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch k {
		case zqkenv.DefaultBrandKey("TEST_BYPASS_AUTH"), zqkenv.AdminBrandKey("TEST_BYPASS_AUTH"), zqkenv.DefaultBrandKey("SESSION_ID"):
			t.Fatalf("forbidden env key present: %s=%s", k, v)
		case zqkenv.DefaultBrandKey("API_KEY"):
			defaultKey = v
		case zqkenv.AdminBrandKey("API_KEY"):
			adminKey = v
		case "GRAPH_ENABLED":
			if v == "" {
				sawGraphEmpty = true
			}
		}
	}
	if !strings.HasPrefix(defaultKey, authcred.APIKeyPrefix) || defaultKey != adminKey {
		t.Fatalf("expected issued API key in both ZQK_API_KEY (%q) and ZQK_ADMIN_API_KEY (%q)", defaultKey, adminKey)
	}
	if !sawGraphEmpty {
		t.Fatalf("expected extra GRAPH_ENABLED= preserved in env")
	}
}
