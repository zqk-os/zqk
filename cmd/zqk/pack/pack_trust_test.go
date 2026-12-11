package packcmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackValidate_ReportsKeyTrustStatus(t *testing.T) {
	packDir := filepath.Join(t.TempDir(), "trust-pack")
	pubKeyPath := filepath.Join(t.TempDir(), "pub.hex")

	initCmd := newInitCmd()
	initCmd.SetOut(&bytes.Buffer{})
	initCmd.SetArgs([]string{"--name", "trust-pack", packDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatalf("pack init: %v", err)
	}

	sealCmd := newSealCmd()
	sealCmd.SetOut(&bytes.Buffer{})
	sealCmd.SetArgs([]string{"--pubkey-out", pubKeyPath, packDir})
	if err := sealCmd.Execute(); err != nil {
		t.Fatalf("pack seal: %v", err)
	}

	// 1. Validate WITHOUT --key: text & JSON must clearly state no trusted key was supplied.
	valNoKeyText := newValidateCmd()
	var noKeyTextBuf bytes.Buffer
	valNoKeyText.SetOut(&noKeyTextBuf)
	valNoKeyText.SetArgs([]string{packDir})
	if err := valNoKeyText.Execute(); err != nil {
		t.Fatalf("validate without key: %v", err)
	}
	if !strings.Contains(noKeyTextBuf.String(), "no external trusted --key supplied") {
		t.Errorf("expected text output to state no trusted key supplied, got: %s", noKeyTextBuf.String())
	}

	valNoKeyJSON := newValidateCmd()
	var noKeyJSONBuf bytes.Buffer
	valNoKeyJSON.SetOut(&noKeyJSONBuf)
	valNoKeyJSON.SetArgs([]string{"--format", "json", packDir})
	if err := valNoKeyJSON.Execute(); err != nil {
		t.Fatalf("validate without key json: %v", err)
	}
	var resNoKey packValidateResult
	if err := json.Unmarshal(noKeyJSONBuf.Bytes(), &resNoKey); err != nil {
		t.Fatalf("unmarshal no-key json: %v", err)
	}
	if resNoKey.KeyTrust != "unverified_no_trusted_key" {
		t.Errorf("expected key_trust=unverified_no_trusted_key, got %q", resNoKey.KeyTrust)
	}

	// 2. Validate WITH --key: text & JSON must report trusted_key and sha256 fingerprint.
	valWithKeyText := newValidateCmd()
	var withKeyTextBuf bytes.Buffer
	valWithKeyText.SetOut(&withKeyTextBuf)
	valWithKeyText.SetArgs([]string{"--key", pubKeyPath, packDir})
	if err := valWithKeyText.Execute(); err != nil {
		t.Fatalf("validate with key: %v", err)
	}
	if !strings.Contains(withKeyTextBuf.String(), "verified with trusted key sha256:") {
		t.Errorf("expected text output to include trusted key fingerprint, got: %s", withKeyTextBuf.String())
	}

	valWithKeyJSON := newValidateCmd()
	var withKeyJSONBuf bytes.Buffer
	valWithKeyJSON.SetOut(&withKeyJSONBuf)
	valWithKeyJSON.SetArgs([]string{"--key", pubKeyPath, "--format", "json", packDir})
	if err := valWithKeyJSON.Execute(); err != nil {
		t.Fatalf("validate with key json: %v", err)
	}
	var resWithKey packValidateResult
	if err := json.Unmarshal(withKeyJSONBuf.Bytes(), &resWithKey); err != nil {
		t.Fatalf("unmarshal with-key json: %v", err)
	}
	if resWithKey.KeyTrust != "trusted_key" || !strings.HasPrefix(resWithKey.KeyFingerprint, "sha256:") {
		t.Errorf("expected trusted_key with sha256 fingerprint, got trust=%q fp=%q", resWithKey.KeyTrust, resWithKey.KeyFingerprint)
	}
}
