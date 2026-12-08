package validation

import (
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGetGlobalIDPrefixesConfig_LogsFallbackOnceAndResetsCleanly(t *testing.T) {
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("Getwd failed: %v", err)
	}
	emptyDir := t.TempDir()
	if err := fileutil.Chdir(emptyDir); err != nil {
		t.Fatalf("Chdir failed: %v", err)
	}
	t.Cleanup(func() {
		_ = fileutil.Chdir(origWD)
		ResetGlobalIDPrefixesConfig()
	})

	ResetGlobalIDPrefixesConfig()
	if missingIDPrefixesLogged.Load() || fallbackIDPrefixesLogged.Load() {
		t.Fatal("expected log-once flags to be false after ResetGlobalIDPrefixesConfig")
	}

	// Repeated calls when optional config is absent must return default prefixes
	// and flip the log-once latches cleanly.
	for i := 0; i < 5; i++ {
		cfg := GetGlobalIDPrefixesConfig()
		if cfg == nil {
			t.Fatalf("call %d: expected non-nil default IDPrefixesConfig", i)
		}
		if len(cfg.GetPrefixesForKind("backlog_item")) == 0 {
			t.Fatalf("call %d: expected default backlog_item prefixes", i)
		}
	}

	if !missingIDPrefixesLogged.Load() {
		t.Fatal("expected missingIDPrefixesLogged to be true after missing-config discovery")
	}
	if !fallbackIDPrefixesLogged.Load() {
		t.Fatal("expected fallbackIDPrefixesLogged to be true after default fallback")
	}

	ResetGlobalIDPrefixesConfig()
	if missingIDPrefixesLogged.Load() || fallbackIDPrefixesLogged.Load() {
		t.Fatal("expected ResetGlobalIDPrefixesConfig to clear log-once flags")
	}
}
