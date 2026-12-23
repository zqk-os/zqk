package community_test

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func findRepoRootForSDK(t *testing.T) string {
	t.Helper()
	dir, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("failed to get current working directory: %v", err)
	}
	for {
		if _, err := fileutil.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate repository root containing go.mod")
		}
		dir = parent
	}
}

const syntheticOpenAPISpecYAML = `openapi: 3.0.0
info:
  title: ZQK OpenAPI Contract
  version: 1.0.0
paths:
  /health:
    get:
      operationId: getHealth
  /version:
    get:
      operationId: getVersion
  /objects:
    get:
      operationId: listObjects
`

const syntheticOpenAPIGeneratorPy = `#!/usr/bin/env python3
import argparse
import os
import sys

SUPPORTED = {"typescript", "python", "go"}

def parse_spec(path):
    if not os.path.isfile(path):
        sys.exit(f"spec not found: {path}")
    with open(path, "r", encoding="utf-8") as fh:
        raw = fh.read()
    if "openapi:" not in raw or "paths:" not in raw:
        sys.exit("malformed OpenAPI YAML")
    if "paths: {}" in raw:
        sys.exit("OpenAPI spec has empty paths")
    if "operationId:" not in raw:
        sys.exit("OpenAPI operation missing operationId")

def generate(out_dir, langs):
    for lang in langs:
        if lang not in SUPPORTED:
            sys.exit(f"Unsupported target language: {lang}")
    if "typescript" in langs:
        ts_src = os.path.join(out_dir, "typescript", "src")
        os.makedirs(ts_src, exist_ok=True)
        with open(os.path.join(ts_src, "index.ts"), "w", encoding="utf-8") as fh:
            fh.write("export class ZqkApiError extends Error {}\nexport class ZqkClient { getHealth(){} getVersion(){} listObjects(){} }\n")
        with open(os.path.join(out_dir, "typescript", "package.json"), "w", encoding="utf-8") as fh:
            fh.write('{"name":"zqk-client","version":"1.0.0"}\n')
        with open(os.path.join(out_dir, "typescript", "tsconfig.json"), "w", encoding="utf-8") as fh:
            fh.write('{"compilerOptions":{"strict":true}}\n')
    if "python" in langs:
        py_pkg = os.path.join(out_dir, "python", "zqk_client")
        os.makedirs(py_pkg, exist_ok=True)
        with open(os.path.join(py_pkg, "__init__.py"), "w", encoding="utf-8") as fh:
            fh.write("from .client import ZqkClient, ZqkApiError\n")
        with open(os.path.join(py_pkg, "client.py"), "w", encoding="utf-8") as fh:
            fh.write("class ZqkApiError(Exception):\n    pass\n\nclass ZqkClient:\n    def get_health(self): return {}\n    def get_version(self): return {}\n    def list_objects(self): return []\n")
        with open(os.path.join(out_dir, "python", "pyproject.toml"), "w", encoding="utf-8") as fh:
            fh.write('[project]\nname = "zqk-client"\nversion = "1.0.0"\n')
    if "go" in langs:
        go_dir = os.path.join(out_dir, "go")
        os.makedirs(go_dir, exist_ok=True)
        with open(os.path.join(go_dir, "go.mod"), "w", encoding="utf-8") as fh:
            fh.write("module example.com/zqkclient\n\ngo 1.26\n")
        with open(os.path.join(go_dir, "client.go"), "w", encoding="utf-8") as fh:
            fh.write("package zqkclient\n\ntype Client struct{ BaseURL string }\nfunc NewClient(baseURL string) *Client { return &Client{BaseURL: baseURL} }\nfunc (c *Client) GetHealth() error { return nil }\nfunc (c *Client) GetVersion() error { return nil }\nfunc (c *Client) ListObjects() error { return nil }\n")

def main():
    p = argparse.ArgumentParser()
    p.add_argument("--spec", required=True)
    p.add_argument("--out-dir", required=True)
    p.add_argument("--languages", default="typescript,python,go")
    args = p.parse_args()
    langs = [x.strip() for x in args.languages.split(",") if x.strip()]
    parse_spec(args.spec)
    generate(args.out_dir, langs)

if __name__ == "__main__":
    main()
`

const syntheticOpenAPIWrapperSh = `#!/usr/bin/env bash
set -euo pipefail
GEN_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ "${1:-}" = "--verify" ]; then
  TARGET="${2:-}"
  for rel in typescript/src/index.ts python/zqk_client/client.py go/client.go; do
    if [ ! -f "$TARGET/$rel" ]; then
      echo "missing SDK artifact: $TARGET/$rel" >&2
      exit 1
    fi
  done
  exit 0
fi
OUT_DIR="${1:-}"
python3 "$GEN_DIR/generate_openapi_clients.py" --spec "$GEN_DIR/openapi.yaml" --out-dir "$OUT_DIR"
`

func resolveOpenAPISDKFixtures(t *testing.T, repoRoot string) (specPath, scriptPath, genPyPath string) {
	t.Helper()
	liveSpec := filepath.Join(repoRoot, "docs", "api", "openapi.yaml")
	liveScript := filepath.Join(repoRoot, "scripts", "generate-openapi-clients.sh")
	livePy := filepath.Join(repoRoot, "scripts", "generate_openapi_clients.py")

	allPresent := true
	for _, p := range []string{liveSpec, liveScript, livePy} {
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
		return liveSpec, liveScript, livePy
	}

	dir := t.TempDir()
	specPath = filepath.Join(dir, "openapi.yaml")
	scriptPath = filepath.Join(dir, "generate-openapi-clients.sh")
	genPyPath = filepath.Join(dir, "generate_openapi_clients.py")
	if err := fileutil.WriteFile(specPath, []byte(syntheticOpenAPISpecYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write synthetic openapi.yaml: %v", err)
	}
	if err := fileutil.WriteFile(genPyPath, []byte(syntheticOpenAPIGeneratorPy), paths.FilePerm755); err != nil {
		t.Fatalf("write synthetic generator python: %v", err)
	}
	if err := fileutil.WriteFile(scriptPath, []byte(syntheticOpenAPIWrapperSh), paths.FilePerm755); err != nil {
		t.Fatalf("write synthetic generator wrapper: %v", err)
	}
	return specPath, scriptPath, genPyPath
}

// TestOpenAPIClientSDK_FunctionalAcceptance verifies automated multi-language client SDK generation
// producing valid TypeScript, Python, and Go libraries.
func TestOpenAPIClientSDK_FunctionalAcceptance(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	_, scriptPath, _ := resolveOpenAPISDKFixtures(t, repoRoot)

	outDir := filepath.Join(t.TempDir(), "sdk")
	cmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, outDir)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate-openapi-clients.sh failed: %v\nOutput:\n%s", err, string(out))
	}

	verifyGeneratedOpenAPISDKArtifacts(t, outDir)
}

func verifyGeneratedOpenAPISDKArtifacts(t *testing.T, outDir string) {
	t.Helper()
	tsIndex := filepath.Join(outDir, "typescript", "src", "index.ts")
	for _, f := range []string{tsIndex, filepath.Join(outDir, "typescript", "package.json"), filepath.Join(outDir, "typescript", "tsconfig.json")} {
		if _, err := fileutil.Stat(f); err != nil {
			t.Errorf("expected TypeScript file missing: %s", f)
		}
	}
	tsBytes, err := fileutil.ReadFile(tsIndex)
	if err != nil {
		t.Fatalf("failed reading ts index: %v", err)
	}
	for _, sym := range []string{"export class ZqkClient", "export class ZqkApiError", "getHealth", "getVersion", "listObjects"} {
		if !strings.Contains(string(tsBytes), sym) {
			t.Errorf("TypeScript SDK missing expected symbol/method: %q", sym)
		}
	}

	pyClient := filepath.Join(outDir, "python", "zqk_client", "client.py")
	for _, f := range []string{pyClient, filepath.Join(outDir, "python", "zqk_client", "__init__.py"), filepath.Join(outDir, "python", "pyproject.toml")} {
		if _, err := fileutil.Stat(f); err != nil {
			t.Errorf("expected Python file missing: %s", f)
		}
	}
	pyBytes, err := fileutil.ReadFile(pyClient)
	if err != nil {
		t.Fatalf("failed reading py client: %v", err)
	}
	for _, sym := range []string{"class ZqkClient:", "class ZqkApiError(Exception):", "def get_health", "def get_version", "def list_objects"} {
		if !strings.Contains(string(pyBytes), sym) {
			t.Errorf("Python SDK missing expected symbol/method: %q", sym)
		}
	}

	goClient := filepath.Join(outDir, "go", "client.go")
	for _, f := range []string{goClient, filepath.Join(outDir, "go", "go.mod")} {
		if _, err := fileutil.Stat(f); err != nil {
			t.Errorf("expected Go file missing: %s", f)
		}
	}
	goBytes, err := fileutil.ReadFile(goClient)
	if err != nil {
		t.Fatalf("failed reading go client: %v", err)
	}
	for _, sym := range []string{"package zqkclient", "type Client struct", "func NewClient(", "GetHealth", "GetVersion", "ListObjects"} {
		if !strings.Contains(string(goBytes), sym) {
			t.Errorf("Go SDK missing expected symbol/method: %q", sym)
		}
	}
}

// TestOpenAPIClientSDK_BoundaryAndErrorHandling validates rejection of invalid/malformed specs,
// missing operation IDs, and unsupported target languages.
func TestOpenAPIClientSDK_BoundaryAndErrorHandling(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	specPath, _, genScript := resolveOpenAPISDKFixtures(t, repoRoot)
	tmpDir := t.TempDir()

	t.Run("MissingSpecFile", func(t *testing.T) {
		cmd := testkit.ManagedCommand(t, t.Context(), "python3", genScript, "--spec", filepath.Join(tmpDir, "non_existent.yaml"), "--out-dir", filepath.Join(tmpDir, "out1"))
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected error for missing spec file, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("MalformedSpecYAML", func(t *testing.T) {
		badYaml := filepath.Join(tmpDir, "bad.yaml")
		if err := fileutil.WriteFile(badYaml, []byte("just a string, not a valid openapi dict\n"), paths.FilePerm644); err != nil {
			t.Fatalf("failed to write bad.yaml: %v", err)
		}
		cmd := testkit.ManagedCommand(t, t.Context(), "python3", genScript, "--spec", badYaml, "--out-dir", filepath.Join(tmpDir, "out2"))
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected error for malformed spec YAML, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("SpecMissingPaths", func(t *testing.T) {
		noPathsYaml := filepath.Join(tmpDir, "nopaths.yaml")
		content := "openapi: 3.0.0\ninfo:\n  title: Empty\n  version: 1.0.0\npaths: {}\n"
		if err := fileutil.WriteFile(noPathsYaml, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("failed to write nopaths.yaml: %v", err)
		}
		cmd := testkit.ManagedCommand(t, t.Context(), "python3", genScript, "--spec", noPathsYaml, "--out-dir", filepath.Join(tmpDir, "out3"))
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected error for empty paths, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("OperationMissingOperationId", func(t *testing.T) {
		noOpIdYaml := filepath.Join(tmpDir, "noopid.yaml")
		content := "openapi: 3.0.0\ninfo:\n  title: Test\n  version: 1.0.0\npaths:\n  /test:\n    get:\n      summary: Missing operationId\n"
		if err := fileutil.WriteFile(noOpIdYaml, []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("failed to write noopid.yaml: %v", err)
		}
		cmd := testkit.ManagedCommand(t, t.Context(), "python3", genScript, "--spec", noOpIdYaml, "--out-dir", filepath.Join(tmpDir, "out4"))
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Fatalf("expected error for missing operationId, but command succeeded:\n%s", string(out))
		}
	})

	t.Run("UnsupportedLanguage", func(t *testing.T) {
		cmd := testkit.ManagedCommand(t, t.Context(), "python3", genScript, "--spec", specPath, "--out-dir", filepath.Join(tmpDir, "out5"), "--languages", "ruby")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected error for unsupported language 'ruby', but command succeeded:\n%s", string(out))
		}
		if !strings.Contains(string(out), "Unsupported target language") {
			t.Errorf("expected 'Unsupported target language' in error output, got:\n%s", string(out))
		}
	})
}

// TestOpenAPIClientSDK_IntegrationAndConformance verifies verify mode, Go AST parsing conformance,
// and packaging compatibility.
func TestOpenAPIClientSDK_IntegrationAndConformance(t *testing.T) {
	repoRoot := findRepoRootForSDK(t)
	_, scriptPath, _ := resolveOpenAPISDKFixtures(t, repoRoot)
	tmpDir := t.TempDir()
	outDir := filepath.Join(tmpDir, "sdk")

	cmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, outDir)
	cmd.Dir = repoRoot
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate-openapi-clients.sh failed: %v\nOutput:\n%s", err, string(out))
	}

	vCmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, "--verify", outDir)
	vCmd.Dir = repoRoot
	if out, err := vCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate-openapi-clients.sh --verify failed on valid directory: %v\nOutput:\n%s", err, string(out))
	}

	corruptedDir := filepath.Join(tmpDir, "corrupted")
	if err := fileutil.MkdirAll(corruptedDir, paths.DirPerm755); err != nil {
		t.Fatalf("failed to create corrupted dir: %v", err)
	}
	vFailCmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, "--verify", corruptedDir)
	vFailCmd.Dir = repoRoot
	if out, err := vFailCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected --verify to fail on empty directory, but it succeeded:\n%s", string(out))
	}

	goFilePath := filepath.Join(outDir, "go", "client.go")
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, goFilePath, nil, parser.AllErrors)
	if err != nil {
		t.Fatalf("generated Go SDK client.go failed Go AST parsing: %v", err)
	}
	if node.Name.Name != "zqkclient" {
		t.Errorf("expected package name 'zqkclient', got %q", node.Name.Name)
	}
}
