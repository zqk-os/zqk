package packcmd

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateCmd_FailsClosedWhenKeyProvidedOnUnsealedPack(t *testing.T) {
	dir := t.TempDir()
	packDir := filepath.Join(dir, "unsealed-pack")

	initCmd := NewPackCmd()
	var buf bytes.Buffer
	initCmd.SetOut(&buf)
	initCmd.SetErr(&buf)
	initCmd.SetArgs([]string{"init", packDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatalf("pack init failed: %v", err)
	}

	pubKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	pubPath := filepath.Join(dir, "trusted.pub")
	if err := fileutil.WriteFileAtomic(pubPath, []byte(hex.EncodeToString(pubKey)), paths.FilePerm644); err != nil {
		t.Fatalf("write pubkey: %v", err)
	}

	valCmd := NewPackCmd()
	buf.Reset()
	valCmd.SetOut(&buf)
	valCmd.SetErr(&buf)
	valCmd.SetArgs([]string{"validate", "--key", pubPath, packDir})
	err = valCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "is unsealed") {
		t.Fatalf("expected fail-closed unsealed error when --key is provided, got: %v", err)
	}
}

func TestValidateCmd_RejectsUnsupportedFormat(t *testing.T) {
	dir := t.TempDir()
	packDir := filepath.Join(dir, "fmt-pack")

	initCmd := NewPackCmd()
	var buf bytes.Buffer
	initCmd.SetOut(&buf)
	initCmd.SetErr(&buf)
	initCmd.SetArgs([]string{"init", packDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatalf("pack init failed: %v", err)
	}

	valCmd := NewPackCmd()
	buf.Reset()
	valCmd.SetOut(&buf)
	valCmd.SetErr(&buf)
	valCmd.SetArgs([]string{"validate", "--format", "xml", packDir})
	err := valCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unsupported format") {
		t.Fatalf("expected unsupported format error, got: %v", err)
	}
}
