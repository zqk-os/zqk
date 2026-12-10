package ollama

import (
	"net"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
)

func TestAdapterEdgeCoverage_DetectDefaultsAndHelpers(t *testing.T) {
	var a Adapter

	// FillDefaults(nil) no-op guard.
	a.FillDefaults(nil)

	// ensureV1 blank guard.
	if got := ensureV1("   "); got != "" {
		t.Fatalf("ensureV1(blank) = %q, want empty", got)
	}

	// disabledLocal via ZQK_LLM_DISABLE_LOCAL_OLLAMA.
	t.Run("disabledLocal_via_zqkenv", func(t *testing.T) {
		t.Setenv("LLM_DISABLE_LOCAL_OLLAMA", "")
		t.Setenv("ZQK_DISABLE_LOCAL_OLLAMA", "1")
		if !disabledLocal() {
			t.Fatalf("expected disabledLocal() true when ZQK_DISABLE_LOCAL_OLLAMA=1")
		}
	})

	// enabledLocal via ZQK_FORCE_LOCAL_OLLAMA and FORCE_LOCAL_OLLAMA.
	t.Run("enabledLocal_variants", func(t *testing.T) {
		t.Setenv("LLM_ENABLE_LOCAL_OLLAMA", "")
		t.Setenv("ZQK_FORCE_LOCAL_OLLAMA", "true")
		t.Setenv("FORCE_LOCAL_OLLAMA", "")
		if !enabledLocal() {
			t.Fatalf("expected enabledLocal() true when ZQK_FORCE_LOCAL_OLLAMA=true")
		}

		t.Setenv("ZQK_FORCE_LOCAL_OLLAMA", "")
		t.Setenv("FORCE_LOCAL_OLLAMA", "1")
		if !enabledLocal() {
			t.Fatalf("expected enabledLocal() true when FORCE_LOCAL_OLLAMA=1")
		}

		t.Setenv("FORCE_LOCAL_OLLAMA", "")
		if enabledLocal() {
			t.Fatalf("expected enabledLocal() false in test without opt-in flags")
		}
	})

	// Detect returns true when enabledLocal is set and an ephemeral loopback listener matches OLLAMA_HOST.
	t.Run("Detect_listening_and_duplicate_target", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		defer func() {
			if closeErr := ln.Close(); closeErr != nil {
				t.Errorf("close listener: %v", closeErr)
			}
		}()

		t.Setenv("LLM_DISABLE_LOCAL_OLLAMA", "")
		t.Setenv("ZQK_DISABLE_LOCAL_OLLAMA", "")
		t.Setenv("LLM_ENABLE_LOCAL_OLLAMA", "1")
		t.Setenv("OLLAMA_HOST", ln.Addr().String())

		if !a.Detect(&llm.Config{}) {
			t.Fatalf("expected Detect to succeed against ephemeral loopback listener %s", ln.Addr().String())
		}

		// Duplicate default target exercises seen[target] deduplication branch.
		t.Setenv("OLLAMA_HOST", "127.0.0.1:11434")
		_ = localListening()
	})
}
