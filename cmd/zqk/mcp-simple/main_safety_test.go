package main

import "testing"

func TestParseServerConfig_RejectsWhitespaceMTLSFlags(t *testing.T) {
	t.Parallel()
	if _, err := parseServerConfig([]string{"-mtls-addr", ":8443", "-cert", "   ", "-key", "k.pem", "-ca", "ca.pem"}); err == nil {
		t.Fatalf("expected error for whitespace-only -cert flag")
	}
	cfg, err := parseServerConfig([]string{"-mtls-addr", "  :8443  ", "-cert", " c.pem ", "-key", " k.pem ", "-ca", " ca.pem "})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.MTLSAddr != ":8443" || cfg.CertFile != "c.pem" || cfg.KeyFile != "k.pem" || cfg.CAFile != "ca.pem" {
		t.Fatalf("expected trimmed mTLS config, got %+v", cfg)
	}
}

func TestRunWithServer_NilServerGuard(t *testing.T) {
	t.Parallel()
	if err := runWithServer(ServerConfig{}, nil); err == nil {
		t.Fatalf("expected error for nil server runner")
	}
}
