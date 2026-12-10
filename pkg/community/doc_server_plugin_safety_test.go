package community_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDocServer_RejectsSymlinkEscapeAndSkipsAppleDouble(t *testing.T) {
	t.Parallel()

	parentDir := t.TempDir()
	docRoot := filepath.Join(parentDir, "docs")
	secretDir := filepath.Join(parentDir, "secret")
	if err := fileutil.MkdirAll(docRoot, 0o750); err != nil {
		t.Fatalf("mkdir docRoot: %v", err)
	}
	if err := fileutil.MkdirAll(secretDir, 0o750); err != nil {
		t.Fatalf("mkdir secretDir: %v", err)
	}

	if err := fileutil.WriteFile(filepath.Join(docRoot, "guide.md"), []byte("# Public Guide\nSafe content."), 0o600); err != nil {
		t.Fatalf("write guide.md: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(docRoot, "._guide.md"), []byte("macOS AppleDouble sidecar"), 0o600); err != nil {
		t.Fatalf("write AppleDouble sidecar: %v", err)
	}
	secretFile := filepath.Join(secretDir, "secret.md")
	if err := fileutil.WriteFile(secretFile, []byte("TOP_SECRET_OUTSIDE_ROOT"), 0o600); err != nil {
		t.Fatalf("write secret.md: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(docRoot, "escape.md")); err != nil {
		t.Fatalf("symlink escape.md: %v", err)
	}

	srv, err := community.NewDocServer(community.DocServerConfig{
		Addr:         "127.0.0.1:0",
		DocRoot:      docRoot,
		EnableSearch: true,
	})
	if err != nil {
		t.Fatalf("NewDocServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	baseURL := srv.URL()
	defer func() { _ = srv.Stop(context.Background()) }()

	// 1. Legitimate doc serves 200 OK.
	resp, err := http.Get(baseURL + "/docs/guide.md")
	if err != nil {
		t.Fatalf("GET /docs/guide.md: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Public Guide") {
		t.Fatalf("expected 200 with Public Guide, got %d: %s", resp.StatusCode, string(body))
	}

	// 2. Symlink escaping DocRoot is rejected with 403 Forbidden.
	resp, err = http.Get(baseURL + "/docs/escape.md")
	if err != nil {
		t.Fatalf("GET /docs/escape.md: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for symlink escape, got %d (body=%q)", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "TOP_SECRET_OUTSIDE_ROOT") {
		t.Fatalf("symlink escape leaked secret content")
	}

	// 3. /api/specs lists only guide.md (excludes symlink escape and AppleDouble sidecar).
	resp, err = http.Get(baseURL + "/api/specs")
	if err != nil {
		t.Fatalf("GET /api/specs: %v", err)
	}
	var specsPayload struct {
		Total int                  `json:"total"`
		Docs  []community.DocEntry `json:"docs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&specsPayload); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode /api/specs: %v", err)
	}
	_ = resp.Body.Close()
	if specsPayload.Total != 1 || len(specsPayload.Docs) != 1 || specsPayload.Docs[0].Path != "guide.md" {
		t.Fatalf("expected only guide.md in /api/specs, got %+v", specsPayload)
	}

	// 4. /api/search does not index or leak symlink escape content.
	resp, err = http.Get(baseURL + "/api/search?q=TOP_SECRET")
	if err != nil {
		t.Fatalf("GET /api/search: %v", err)
	}
	var searchPayload struct {
		Matches int `json:"matches"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&searchPayload); err != nil {
		_ = resp.Body.Close()
		t.Fatalf("decode /api/search: %v", err)
	}
	_ = resp.Body.Close()
	if searchPayload.Matches != 0 {
		t.Fatalf("expected 0 search matches for escaped symlink content, got %d", searchPayload.Matches)
	}
}

func TestPluginManager_ScanSkipsAppleDoubleAndListsSorted(t *testing.T) {
	t.Parallel()

	pluginDir := t.TempDir()
	manifests := []community.PluginManifest{
		{Name: "zeta-plugin", Version: "1.0.0", Entrypoint: "./zeta"},
		{Name: "alpha-plugin", Version: "1.2.0", Entrypoint: "./alpha"},
		{Name: "mid-plugin", Version: "0.9.0", Entrypoint: "./mid"},
	}
	for _, m := range manifests {
		if err := community.SaveManifestFile(filepath.Join(pluginDir, m.Name+".json"), m); err != nil {
			t.Fatalf("SaveManifestFile(%s): %v", m.Name, err)
		}
	}
	// Plant invalid binary AppleDouble sidecar that must be skipped cleanly.
	if err := fileutil.WriteFile(filepath.Join(pluginDir, "._alpha-plugin.json"), []byte{0x00, 0x05, 0x16, 0x07}, 0o600); err != nil {
		t.Fatalf("write AppleDouble sidecar: %v", err)
	}

	pm := community.NewPluginManager(pluginDir)
	count, err := pm.ScanPluginsDirectory(pluginDir)
	if err != nil {
		t.Fatalf("ScanPluginsDirectory failed on AppleDouble sidecar: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 plugins loaded, got %d", count)
	}

	listed := pm.ListPlugins()
	if len(listed) != 3 {
		t.Fatalf("expected 3 listed plugins, got %d", len(listed))
	}
	wantOrder := []string{"alpha-plugin", "mid-plugin", "zeta-plugin"}
	for i, want := range wantOrder {
		if listed[i].Name != want {
			t.Fatalf("ListPlugins()[%d] = %q, want %q (full=%v)", i, listed[i].Name, want, listed)
		}
	}
}

func TestVerifyPluginChecksum_ConstantTimeMatchAndMismatch(t *testing.T) {
	t.Parallel()

	payload := []byte("deterministic plugin binary content")
	path := filepath.Join(t.TempDir(), "plugin.bin")
	if err := fileutil.WriteFile(path, payload, 0o600); err != nil {
		t.Fatalf("write plugin.bin: %v", err)
	}
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	if err := community.VerifyPluginChecksum(path, strings.ToUpper(hexSum)); err != nil {
		t.Fatalf("expected checksum match, got: %v", err)
	}
	if err := community.VerifyPluginChecksum(path, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected mismatch error for wrong checksum")
	}
	if err := community.VerifyPluginChecksum(path, "   "); err == nil {
		t.Fatal("expected error for blank checksum")
	}
}
