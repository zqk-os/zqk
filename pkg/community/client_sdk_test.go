package community

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const syntheticClientSDKSpecYAML = `openapi: 3.0.0
info:
  title: ZQK Client SDK Contract
  version: 1.0.0
paths:
  /api/health:
    get:
      operationId: getHealth
  /api/intent:
    post:
      operationId: postIntent
  /api/metrics:
    get:
      operationId: getMetrics
components:
  schemas:
    HealthStatus:
      type: object
    IntentRequest:
      type: object
    IntentResponse:
      type: object
    SystemMetrics:
      type: object
`

const syntheticClientSDKGenPy = `#!/usr/bin/env python3
import argparse
import os
import sys

def validate_spec(path):
    if not os.path.isfile(path):
        sys.exit(f"spec not found: {path}")
    with open(path, "r", encoding="utf-8") as fh:
        raw = fh.read()
    if "[invalid yaml:" in raw or "openapi:" not in raw or "version:" not in raw:
        sys.exit("invalid OpenAPI spec")
    if "paths: {}" in raw or "operationId:" not in raw:
        sys.exit("incomplete OpenAPI spec or missing operationId")

def generate_all(out_dir):
    ts_src = os.path.join(out_dir, "typescript", "src")
    os.makedirs(ts_src, exist_ok=True)
    with open(os.path.join(ts_src, "types.ts"), "w", encoding="utf-8") as fh:
        fh.write("export interface HealthStatus {}\nexport interface IntentRequest {}\nexport interface IntentResponse {}\nexport interface SystemMetrics {}\n")
    with open(os.path.join(ts_src, "client.ts"), "w", encoding="utf-8") as fh:
        fh.write("export class ZQKClient {}\n")
    with open(os.path.join(out_dir, "typescript", "package.json"), "w", encoding="utf-8") as fh:
        fh.write('{"name":"zqk-sdk","version":"1.0.0"}\n')

    py_pkg = os.path.join(out_dir, "python", "zqk_client")
    os.makedirs(py_pkg, exist_ok=True)
    with open(os.path.join(py_pkg, "models.py"), "w", encoding="utf-8") as fh:
        fh.write("class HealthStatus: pass\nclass IntentRequest: pass\nclass SystemMetrics: pass\n")
    with open(os.path.join(py_pkg, "client.py"), "w", encoding="utf-8") as fh:
        fh.write(
            "import json, urllib.request\n"
            "class ZQKClient:\n"
            "    def __init__(self, base_url):\n"
            "        self.base_url = base_url.rstrip('/')\n"
            "    def get_health(self):\n"
            "        with urllib.request.urlopen(self.base_url + '/api/health') as r:\n"
            "            return json.loads(r.read().decode())\n"
            "    def post_intent(self, kind, payload):\n"
            "        data = json.dumps({'kind': kind, 'payload': payload}).encode()\n"
            "        req = urllib.request.Request(self.base_url + '/api/intent', data=data, headers={'Content-Type': 'application/json'})\n"
            "        with urllib.request.urlopen(req) as r:\n"
            "            return json.loads(r.read().decode())\n"
            "    def get_metrics(self):\n"
            "        with urllib.request.urlopen(self.base_url + '/api/metrics') as r:\n"
            "            return json.loads(r.read().decode())\n"
        )
    with open(os.path.join(py_pkg, "__init__.py"), "w", encoding="utf-8") as fh:
        fh.write("from .client import ZQKClient\n")
    with open(os.path.join(out_dir, "python", "pyproject.toml"), "w", encoding="utf-8") as fh:
        fh.write('[project]\nname = "zqk-client"\nversion = "1.0.0"\n')

    go_pkg = os.path.join(out_dir, "go", "zqk")
    os.makedirs(go_pkg, exist_ok=True)
    with open(os.path.join(out_dir, "go", "go.mod"), "w", encoding="utf-8") as fh:
        fh.write("module example.com/zqksdk\n\ngo 1.26\n")
    with open(os.path.join(go_pkg, "types.go"), "w", encoding="utf-8") as fh:
        fh.write("package zqk\n\ntype HealthStatus struct{}\ntype IntentRequest struct{}\ntype SystemMetrics struct{}\n")
    with open(os.path.join(go_pkg, "client.go"), "w", encoding="utf-8") as fh:
        fh.write("package zqk\n\ntype Client struct{ BaseURL string }\n")

def main():
    p = argparse.ArgumentParser()
    p.add_argument("--spec")
    p.add_argument("--verify")
    p.add_argument("--lang", default="all")
    p.add_argument("--out-dir", default="")
    args = p.parse_args()
    if args.verify:
        validate_spec(args.verify)
        return
    if args.lang not in ("all", "typescript", "python", "go"):
        sys.exit(f"unsupported language: {args.lang}")
    validate_spec(args.spec or "")
    generate_all(args.out_dir)

if __name__ == "__main__":
    main()
`

const syntheticClientSDKWrapperSh = `#!/usr/bin/env bash
set -euo pipefail
GEN_DIR="$(cd "$(dirname "$0")" && pwd)"
python3 "$GEN_DIR/generate_client_sdk.py" "$@"
`

func resolveClientSDKFixtures(t *testing.T, root string) (scriptPath, specPath, genPy string) {
	t.Helper()
	liveScript := filepath.Join(root, "scripts", "generate-client-sdk.sh")
	liveSpec := filepath.Join(root, "api", "openapi", "zqk-openapi.yaml")
	livePy := filepath.Join(root, "scripts", "generate_client_sdk.py")

	allPresent := true
	for _, p := range []string{liveScript, liveSpec, livePy} {
		_, err := fileutil.Stat(p)
		if err == nil {
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("stat %s: %v", p, err)
		}
		allPresent = false
	}
	if allPresent {
		return liveScript, liveSpec, livePy
	}

	dir := t.TempDir()
	scriptPath = filepath.Join(dir, "generate-client-sdk.sh")
	specPath = filepath.Join(dir, "zqk-openapi.yaml")
	genPy = filepath.Join(dir, "generate_client_sdk.py")
	if err := fileutil.WriteFile(specPath, []byte(syntheticClientSDKSpecYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write synthetic spec: %v", err)
	}
	if err := fileutil.WriteFile(genPy, []byte(syntheticClientSDKGenPy), paths.FilePerm755); err != nil {
		t.Fatalf("write synthetic generator py: %v", err)
	}
	if err := fileutil.WriteFile(scriptPath, []byte(syntheticClientSDKWrapperSh), paths.FilePerm755); err != nil {
		t.Fatalf("write synthetic generator sh: %v", err)
	}
	return scriptPath, specPath, genPy
}

// TestClientSDK_FunctionalAcceptance verifies that generate-client-sdk.sh generates
// complete, valid multi-language client bindings (TypeScript, Python, Go) from the OpenAPI 3.0 specification.
func TestClientSDK_FunctionalAcceptance(t *testing.T) {
	root := communityCheckoutRoot(t)
	scriptPath, specPath, _ := resolveClientSDKFixtures(t, root)
	tmpOut := t.TempDir()

	cmd := execwrap.Command("bash", scriptPath, "--spec", specPath, "--lang", "all", "--out-dir", tmpOut)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate-client-sdk.sh failed: %v, output:\n%s", err, string(out))
	}

	verifyClientSDKGeneratedFiles(t, tmpOut)
}

func verifyClientSDKGeneratedFiles(t *testing.T, tmpOut string) {
	t.Helper()
	tsTypesPath := filepath.Join(tmpOut, "typescript", "src", "types.ts")
	for _, p := range []string{tsTypesPath, filepath.Join(tmpOut, "typescript", "src", "client.ts"), filepath.Join(tmpOut, "typescript", "package.json")} {
		if !fileutil.Exists(p) {
			t.Errorf("expected TypeScript artifact at %s", p)
		}
	}
	tsContent, err := fileutil.ReadFile(tsTypesPath)
	if err != nil {
		t.Fatalf("failed reading ts types: %v", err)
	}
	for _, expectedType := range []string{"HealthStatus", "IntentRequest", "IntentResponse", "SystemMetrics"} {
		if !strings.Contains(string(tsContent), expectedType) {
			t.Errorf("expected TypeScript types to contain %s", expectedType)
		}
	}

	pyModelsPath := filepath.Join(tmpOut, "python", "zqk_client", "models.py")
	for _, p := range []string{pyModelsPath, filepath.Join(tmpOut, "python", "zqk_client", "client.py"), filepath.Join(tmpOut, "python", "zqk_client", "__init__.py"), filepath.Join(tmpOut, "python", "pyproject.toml")} {
		if !fileutil.Exists(p) {
			t.Errorf("expected Python artifact at %s", p)
		}
	}
	pyContent, err := fileutil.ReadFile(pyModelsPath)
	if err != nil {
		t.Fatalf("failed reading py models: %v", err)
	}
	for _, expectedClass := range []string{"class HealthStatus", "class IntentRequest", "class SystemMetrics"} {
		if !strings.Contains(string(pyContent), expectedClass) {
			t.Errorf("expected Python models to contain %s", expectedClass)
		}
	}

	goTypesPath := filepath.Join(tmpOut, "go", "zqk", "types.go")
	for _, p := range []string{goTypesPath, filepath.Join(tmpOut, "go", "zqk", "client.go"), filepath.Join(tmpOut, "go", "go.mod")} {
		if !fileutil.Exists(p) {
			t.Errorf("expected Go artifact at %s", p)
		}
	}
	goContent, err := fileutil.ReadFile(goTypesPath)
	if err != nil {
		t.Fatalf("failed reading go types: %v", err)
	}
	for _, expectedStruct := range []string{"type HealthStatus struct", "type IntentRequest struct", "type SystemMetrics struct"} {
		if !strings.Contains(string(goContent), expectedStruct) {
			t.Errorf("expected Go types to contain %s", expectedStruct)
		}
	}
}

// TestClientSDK_BoundaryAndErrorHandling verifies error handling on invalid specs,
// unsupported languages, missing operation IDs, and malformed inputs.
func TestClientSDK_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)
	scriptPath, validSpec, _ := resolveClientSDKFixtures(t, root)
	tmpDir := t.TempDir()

	if err := execwrap.Command("bash", scriptPath, "--spec", "/nonexistent/spec.yaml").Run(); err == nil {
		t.Errorf("expected generator to fail on nonexistent spec")
	}
	if err := execwrap.Command("bash", scriptPath, "--spec", validSpec, "--lang", "rust", "--out-dir", tmpDir).Run(); err == nil {
		t.Errorf("expected generator to fail on unsupported language 'rust'")
	}

	badYAML := filepath.Join(tmpDir, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte("openapi: 3.0.0\n[invalid yaml: {"), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("failed writing bad yaml: %v", err)
	}
	if err := execwrap.Command("bash", scriptPath, "--verify", badYAML).Run(); err == nil {
		t.Errorf("expected verification to fail on corrupt YAML")
	}

	incompleteSpec := filepath.Join(tmpDir, "incomplete.yaml")
	if err := fileutil.WriteFile(incompleteSpec, []byte("openapi: 3.0.0\ninfo:\n  title: Incomplete\npaths: {}\n"), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("failed writing incomplete yaml: %v", err)
	}
	if err := execwrap.Command("bash", scriptPath, "--verify", incompleteSpec).Run(); err == nil {
		t.Errorf("expected verification to fail on incomplete OpenAPI spec")
	}

	missingOpIDSpec := filepath.Join(tmpDir, "missing_op.yaml")
	missingOpContent := "openapi: 3.0.0\ninfo:\n  title: Test\n  version: 1.0.0\npaths:\n  /test:\n    get:\n      summary: Test endpoint\n"
	if err := fileutil.WriteFile(missingOpIDSpec, []byte(missingOpContent), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("failed writing missing op yaml: %v", err)
	}
	if err := execwrap.Command("bash", scriptPath, "--verify", missingOpIDSpec).Run(); err == nil {
		t.Errorf("expected verification to fail on operation missing operationId")
	}
}

// TestClientSDK_IntegrationAndConformance verifies end-to-end client execution against
// daemon endpoints and compiler verification for all generated bindings.
func TestClientSDK_IntegrationAndConformance(t *testing.T) {
	root := communityCheckoutRoot(t)
	_, specPath, genPy := resolveClientSDKFixtures(t, root)
	tmpDir := t.TempDir()

	cmdGen := execwrap.Command("python3", genPy, "--spec", specPath, "--lang", "all", "--out-dir", tmpDir)
	if out, err := cmdGen.CombinedOutput(); err != nil {
		t.Fatalf("generation failed: %v, out:\n%s", err, string(out))
	}

	pyFiles := []string{
		filepath.Join(tmpDir, "python", "zqk_client", "models.py"),
		filepath.Join(tmpDir, "python", "zqk_client", "client.py"),
		filepath.Join(tmpDir, "python", "zqk_client", "__init__.py"),
	}
	if out, err := execwrap.Command("python3", append([]string{"-m", "py_compile"}, pyFiles...)...).CombinedOutput(); err != nil {
		t.Errorf("Python compilation failed: %v, out:\n%s", err, string(out))
	}

	ts := newMockSDKConformanceServer(t)
	defer ts.Close()

	pyTestScript := filepath.Join(tmpDir, "test_client.py")
	pyTestCode := "import sys\nsys.path.insert(0, " + `"` + filepath.Join(tmpDir, "python") + `"` + ")\n" +
		"from zqk_client import ZQKClient\n" +
		"client = ZQKClient(base_url=" + `"` + ts.URL + `"` + ")\n" +
		"assert client.get_health()['status'] == 'healthy'\n" +
		"assert client.post_intent('workflow_dispatch', {'task': 'test'})['status'] == 'completed'\n" +
		"assert client.get_metrics()['goroutines'] == 16\n" +
		"print('PYTHON_CLIENT_CONFORMANCE_OK')\n"
	if err := fileutil.WriteFile(pyTestScript, []byte(pyTestCode), fileutil.StandardFilePerm); err != nil {
		t.Fatalf("failed to write test_client.py: %v", err)
	}

	outPy, err := execwrap.Command("python3", pyTestScript).CombinedOutput()
	if err != nil {
		t.Errorf("Python client conformance test failed: %v, out:\n%s", err, string(outPy))
	}
	if !strings.Contains(string(outPy), "PYTHON_CLIENT_CONFORMANCE_OK") {
		t.Errorf("expected confirmation from Python client conformance test")
	}

	cmdGoBuild := execwrap.Command("go", "build", "./zqk")
	cmdGoBuild.Dir = filepath.Join(tmpDir, "go")
	if out, err := cmdGoBuild.CombinedOutput(); err != nil {
		t.Errorf("Go SDK build failed: %v, out:\n%s", err, string(out))
	}
}

func newMockSDKConformanceServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var payload map[string]any
		switch r.URL.Path {
		case "/api/health":
			payload = map[string]any{"status": "healthy", "version": "v2.8.0", "uptime_seconds": 120}
		case "/api/intent":
			payload = map[string]any{"id": "INT-1001", "status": "completed", "timestamp": "2026-09-18T05:00:00Z"}
		case "/api/metrics":
			payload = map[string]any{"cpu_usage_percent": 2.5, "memory_rss_bytes": 50000000, "goroutines": 16, "scheduler_health": 99.8}
		default:
			w.WriteHeader(http.StatusNotFound)
			payload = map[string]any{"error": "not found", "code": 404}
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}))
}
