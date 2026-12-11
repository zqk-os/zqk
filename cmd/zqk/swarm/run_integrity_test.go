package swarm

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/swarm/pack"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRunSwarmPackage_DryRunRejectsTamperedPack(t *testing.T) {
	packDir := t.TempDir()
	manifestPath := filepath.Join(packDir, "swarm.yaml")
	manifestYAML := `schema: https://zqk.dev/schemas/swarm_package_spec.schema.json
name: sealed-dryrun-test
version: 1.0.0
description: Test pack for dry-run integrity check
license: Apache-2.0
agents:
  - name: Lead
    role: software_engineer
    system_prompt: Execute safely.
tasks:
  - id: task-1
    title: Execute work
    role: software_engineer
`
	if err := fileutil.WriteSecureFile(manifestPath, []byte(manifestYAML)); err != nil {
		t.Fatalf("write swarm.yaml: %v", err)
	}

	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if _, err := pack.SealPack(packDir, privKey, "test-signer@zqk.dev"); err != nil {
		t.Fatalf("seal pack: %v", err)
	}

	// 1. Valid sealed pack passes --dry-run and reports seal trust state.
	cmdValid := NewTopLevelRunCmd()
	var validBuf bytes.Buffer
	cmdValid.SetOut(&validBuf)
	cmdValid.SetArgs([]string{packDir, "--dry-run"})
	if err := cmdValid.Execute(); err != nil {
		t.Fatalf("expected valid sealed pack --dry-run to succeed, got: %v", err)
	}
	if !strings.Contains(validBuf.String(), "no external trusted --key supplied") {
		t.Errorf("expected dry-run output to state seal trust status, got:\n%s", validBuf.String())
	}

	// 2. Tamper with swarm.yaml without re-sealing.
	raw, err := fileutil.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	tampered := strings.Replace(string(raw), "Execute work", "EVIL Execute work", 1)
	if err := fileutil.WriteSecureFile(manifestPath, []byte(tampered)); err != nil {
		t.Fatalf("write tampered manifest: %v", err)
	}

	cmdTampered := NewTopLevelRunCmd()
	var tamperedBuf bytes.Buffer
	cmdTampered.SetOut(&tamperedBuf)
	cmdTampered.SetErr(&tamperedBuf)
	cmdTampered.SetArgs([]string{packDir, "--dry-run"})
	err = cmdTampered.Execute()
	if err == nil {
		t.Fatalf("expected --dry-run to reject tampered pack, got nil (out: %s)", tamperedBuf.String())
	}
	if !strings.Contains(err.Error(), "integrity verification failed") || !strings.Contains(err.Error(), "tampering detected") {
		t.Errorf("expected integrity/tampering error, got: %v", err)
	}
}
