package cli

import (
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRedactSecrets_CoversAllSecretShapes(t *testing.T) {
	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"
	pemHeader := "-----" + "BEGIN RSA " + "PRIVATE " + "KEY-----"
	pemFooter := "-----" + "END RSA " + "PRIVATE " + "KEY-----"
	pemKey := pemHeader + "\nMIIEpAIBAAKCAQEA\n" + pemFooter
	ghToken := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz123456"
	zqkKey := "zqk_ak_" + "9f8e7d6c5b4a3210fedcba98"
	bearer := "Bearer " + "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.sig"
	kvSecret := "token=" + "super_secret_value_12345"
	highEntropy := "x9K2mP7qR4vW8zB3nL6jF1cD5hG0tY9sA2eU4iO8"

	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{name: "aws_access_key", input: "Secret probe " + awsKey, secret: awsKey},
		{name: "pem_private_key", input: "key=" + pemKey, secret: "MIIEpAIBAAKCAQEA"},
		{name: "github_pat", input: "auth " + ghToken, secret: ghToken},
		{name: "zqk_api_key", input: "use " + zqkKey, secret: zqkKey},
		{name: "bearer_header", input: bearer, secret: "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
		{name: "kv_token", input: kvSecret, secret: "super_secret_value_12345"},
		{name: "high_entropy_token", input: "val " + highEntropy, secret: highEntropy},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Fatalf("secret leaked in RedactSecrets(%q) -> %q", tc.input, got)
			}
			if !strings.Contains(got, redactedPlaceholder) {
				t.Fatalf("expected %q placeholder in %q", redactedPlaceholder, got)
			}
			if !ContainsSecret(tc.input) {
				t.Fatalf("expected ContainsSecret(%q) == true", tc.input)
			}
		})
	}

	// Normal command text must remain untouched
	benign := "zqk system doctor --format yaml"
	if got := RedactSecrets(benign); got != benign {
		t.Fatalf("benign string mutated: got %q want %q", got, benign)
	}
}

func TestTimeoutHook_NormalizeAndSanitizeRedactsFlagValuesAndSecrets(t *testing.T) {
	h := &TimeoutHook{}
	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"

	args := []string{"goal", "--title", "Secret probe " + awsKey, "--file", "g.md", "--cas"}
	normalized := h.normalizeCommand("zqk new", args)
	if strings.Contains(normalized, awsKey) || strings.Contains(normalized, "Secret probe") {
		t.Fatalf("normalized command leaked secret/title value: %q", normalized)
	}
	if !strings.Contains(normalized, "--title <arg>") {
		t.Fatalf("expected --title <arg> in %q", normalized)
	}

	sanitized := h.sanitizeArgs(args)
	joined := strings.Join(sanitized, " ")
	if strings.Contains(joined, awsKey) || strings.Contains(joined, "Secret probe") {
		t.Fatalf("sanitized args leaked secret/title value: %q", joined)
	}

	errMsg := h.sanitizeError(errors.New("failed with " + awsKey))
	if strings.Contains(errMsg, awsKey) {
		t.Fatalf("sanitized error leaked secret: %q", errMsg)
	}

	safeFlags := sanitizeFlagMap(map[string]any{
		"title": "probe " + awsKey,
		"cas":   true,
	})
	if strings.Contains(safeFlags["title"].(string), awsKey) {
		t.Fatalf("sanitizeFlagMap leaked secret: %+v", safeFlags)
	}
}

func TestFileMetricsStore_Persists0600AndRedactsSecrets_Issue1951(t *testing.T) {
	tmpDir := t.TempDir()
	metricsPath := filepath.Join(tmpDir, "command_metrics.json")
	chunksDir := filepath.Join(tmpDir, "command_metrics")
	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore failed: %v", err)
	}
	store.chunksDir = chunksDir

	awsKey := "AKIA" + "IOSFODNN7EXAMPLE"
	h := &TimeoutHook{}
	args := []string{"goal", "--title", "Secret probe " + awsKey, "--file", "g.md", "--cas"}
	normalized := h.normalizeCommand("zqk new", args)

	metric := &CommandMetric{
		Command:       "zqk new --title " + awsKey,
		NormalizedCmd: normalized,
		Duration:      15 * time.Millisecond,
		Success:       true,
		Timestamp:     time.Now().UTC(),
	}
	if err := store.RecordCommandExecution(metric); err != nil {
		t.Fatalf("RecordCommandExecution failed: %v", err)
	}

	// Verify append-only delta log immediately enforces 0600 permissions and leaks no secrets.
	deltaPath := store.deltaLogPath()
	deltaRaw, err := fileutil.ReadFile(deltaPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", deltaPath, err)
	}
	if strings.Contains(string(deltaRaw), awsKey) {
		t.Fatalf("delta log leaked AWS key:\n%s", string(deltaRaw))
	}
	if runtime.GOOS != "windows" {
		info, statErr := fileutil.Stat(deltaPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", deltaPath, statErr)
		}
		if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
			t.Fatalf("delta log permissions = %04o, want %04o", perm, paths.FilePerm600)
		}
	}

	// Compact deltas into command_metrics.json and verify 0600 permissions and redaction.
	if err := store.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	raw, err := fileutil.ReadFile(metricsPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", metricsPath, err)
	}
	if strings.Contains(string(raw), awsKey) {
		t.Fatalf("command_metrics.json leaked AWS key:\n%s", string(raw))
	}

	if runtime.GOOS != "windows" {
		info, statErr := fileutil.Stat(metricsPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", metricsPath, statErr)
		}
		if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
			t.Fatalf("command_metrics.json permissions = %04o, want %04o", perm, paths.FilePerm600)
		}
	}

	// Verify day rollover chunk also uses 0600 permissions and leaks no secrets
	if err := store.RollDay("2026-12-05"); err != nil {
		t.Fatalf("RollDay failed: %v", err)
	}
	chunkPath := filepath.Join(chunksDir, "command_metrics_20261205.json")
	chunkRaw, err := fileutil.ReadFile(chunkPath)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", chunkPath, err)
	}
	if strings.Contains(string(chunkRaw), awsKey) {
		t.Fatalf("rolled chunk leaked AWS key:\n%s", string(chunkRaw))
	}
	if runtime.GOOS != "windows" {
		info, statErr := fileutil.Stat(chunkPath)
		if statErr != nil {
			t.Fatalf("Stat(%s) failed: %v", chunkPath, statErr)
		}
		if perm := info.Mode().Perm(); perm != paths.FilePerm600 {
			t.Fatalf("rolled chunk permissions = %04o, want %04o", perm, paths.FilePerm600)
		}
	}
}
