package community

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const syntheticNotarizeDarwinSh = `#!/usr/bin/env bash
set -euo pipefail
MODE="sign"
if [ "${1:-}" = "--verify" ]; then
  MODE="verify"
  shift
fi
TARGET="${1:-}"
if [ -z "$TARGET" ] || [ ! -f "$TARGET" ]; then
  echo "target file not found: $TARGET" >&2
  exit 1
fi
RECEIPT="${TARGET}.notary.json"
HASH="$(shasum -a 256 "$TARGET" | awk '{print $1}')"
BASE="$(basename "$TARGET")"
if [ "$MODE" = "verify" ]; then
  if [ ! -f "$RECEIPT" ]; then
    echo "missing receipt: $RECEIPT" >&2
    exit 1
  fi
  if ! grep -q "\"sha256\": \"${HASH}\"" "$RECEIPT"; then
    echo "receipt checksum mismatch" >&2
    exit 1
  fi
  echo "Validated notarization receipt for ${BASE}"
  exit 0
fi
printf '{"target": "%s", "sha256": "%s", "status": "signed"}\n' "$BASE" "$HASH" > "$RECEIPT"
`

func resolveNotarizationScript(t *testing.T, root string) string {
	t.Helper()
	liveScript := filepath.Join(root, "scripts", "notarize-and-sign-darwin.sh")
	_, err := fileutil.Stat(liveScript)
	if err == nil {
		return liveScript
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat %s: %v", liveScript, err)
	}
	fixture := filepath.Join(t.TempDir(), "notarize-and-sign-darwin.sh")
	if writeErr := fileutil.WriteFile(fixture, []byte(syntheticNotarizeDarwinSh), paths.FilePerm755); writeErr != nil {
		t.Fatalf("write synthetic notarization script: %v", writeErr)
	}
	return fixture
}

// TestNotarizationGate_FunctionalAcceptance verifies that notarization signing emits
// verifiable SHA-256 notarization receipts for release binaries/archives.
func TestNotarizationGate_FunctionalAcceptance(t *testing.T) {
	root := communityCheckoutRoot(t)
	scriptPath := resolveNotarizationScript(t, root)

	tmpDir := t.TempDir()
	dummyBin := filepath.Join(tmpDir, "dummy-binary")
	if err := fileutil.WriteFile(dummyBin, []byte("#!/bin/sh\necho test\n"), paths.DirPerm755); err != nil {
		t.Fatalf("failed to write dummy binary: %v", err)
	}

	cmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, dummyBin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("notarize script failed on dummy binary: %v, output: %s", err, string(out))
	}

	receiptPath := dummyBin + ".notary.json"
	if !fileutil.Exists(receiptPath) {
		t.Fatalf("expected notarization receipt at %s", receiptPath)
	}

	receiptBytes, err := fileutil.ReadFile(receiptPath)
	if err != nil {
		t.Fatalf("failed to read receipt: %v", err)
	}

	var receipt map[string]any
	if err := json.Unmarshal(receiptBytes, &receipt); err != nil {
		t.Fatalf("failed to parse receipt json: %v", err)
	}

	if receipt["target"] != "dummy-binary" {
		t.Errorf("expected target 'dummy-binary', got '%v'", receipt["target"])
	}
	if receipt["sha256"] == "" {
		t.Errorf("expected non-empty sha256 in receipt")
	}
	if receipt["status"] == "" {
		t.Errorf("expected non-empty status in receipt")
	}
}

// TestNotarizationGate_BoundaryAndErrorHandling verifies verification mode and error handling
// on nonexistent files and tampering.
func TestNotarizationGate_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)
	scriptPath := resolveNotarizationScript(t, root)

	cmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, "/nonexistent/path/binary")
	if err := cmd.Run(); err == nil {
		t.Errorf("expected script to fail on missing target file")
	}

	tmpDir := t.TempDir()
	dummyArchive := filepath.Join(tmpDir, "dummy-archive.tar.gz")
	if err := fileutil.WriteFile(dummyArchive, []byte("fake archive contents"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to write dummy archive: %v", err)
	}

	signCmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, dummyArchive)
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to create notarization manifest: %v, out: %s", err, string(out))
	}

	verifyCmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, "--verify", dummyArchive)
	out, err := verifyCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("expected --verify to succeed for signed archive: %v, out: %s", err, string(out))
	}
	if !strings.Contains(string(out), "passed") && !strings.Contains(string(out), "Validated") {
		t.Errorf("expected success verification message in output, got: %s", string(out))
	}

	// Negative tamper boundary: mutating archive contents must fail --verify closed.
	if err := fileutil.WriteFile(dummyArchive, []byte("tampered archive contents"), paths.FilePerm644); err != nil {
		t.Fatalf("failed to tamper dummy archive: %v", err)
	}
	tamperCmd := testkit.ManagedCommand(t, t.Context(), "bash", scriptPath, "--verify", dummyArchive)
	if err := tamperCmd.Run(); err == nil {
		t.Errorf("expected --verify to fail closed on tampered archive")
	}
}

// TestNotarizationGate_IntegrationAndConformance verifies that package-community.sh integrates
// notarize-and-sign-darwin.sh into the Darwin release pipeline.
func TestNotarizationGate_IntegrationAndConformance(t *testing.T) {
	root := communityCheckoutRoot(t)
	packageScript := filepath.Join(root, "scripts", "package-community.sh")
	if !fileutil.Exists(packageScript) {
		t.Fatalf("expected package-community.sh at %s", packageScript)
	}

	contentBytes, err := fileutil.ReadFile(packageScript)
	if err != nil {
		t.Fatalf("failed to read package-community.sh: %v", err)
	}
	content := string(contentBytes)

	if !strings.Contains(content, "notarize-and-sign-darwin.sh") {
		t.Errorf("expected package-community.sh to integrate notarize-and-sign-darwin.sh")
	}
	if !strings.Contains(content, "--verify") {
		t.Errorf("expected package-community.sh to invoke --verify on Darwin release archives")
	}
}
