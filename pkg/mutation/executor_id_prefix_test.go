package mutation

import (
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/validation"
)

func mutationRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func TestResolveKindIDPrefix_RegistryParityAllKinds(t *testing.T) {
	repoRoot := mutationRepoRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", repoRoot)
	t.Setenv("ZQK_TEST_ROOT", "")
	validation.ResetGlobalIDPrefixesConfig()
	t.Cleanup(validation.ResetGlobalIDPrefixesConfig)

	cfg := validation.GetGlobalIDPrefixesConfig()
	if cfg == nil || len(cfg.KindToPrefixes) == 0 {
		t.Fatal("expected non-empty id_prefixes_config KindToPrefixes")
	}

	// Explicit regression check for the 5 kinds that previously diverged in canonicalKindIDPrefixes.
	criticalExpected := map[string]string{
		"technical_debt": "TDE",
		"milestone":      "MIL",
		"risk_blocker":   "RIS",
		"workstream":     "WS",
		"roadmap":        "ROAD",
	}
	for kind, want := range criticalExpected {
		if got := resolveKindIDPrefix(kind); got != want {
			t.Fatalf("resolveKindIDPrefix(%q) = %q, want %q", kind, got, want)
		}
	}

	kinds := make([]string, 0, len(cfg.KindToPrefixes))
	for k := range cfg.KindToPrefixes {
		kinds = append(kinds, k)
	}
	slices.Sort(kinds)

	for _, kind := range kinds {
		prefixes := cfg.KindToPrefixes[kind]
		if len(prefixes) == 0 {
			continue
		}
		wantPrefix := strings.ToUpper(strings.TrimRight(strings.TrimSpace(prefixes[0]), "-"))
		t.Run(kind, func(t *testing.T) {
			if got := resolveKindIDPrefix(kind); got != wantPrefix {
				t.Fatalf("resolveKindIDPrefix(%q) = %q, want %q (from id_prefixes_config %v)", kind, got, wantPrefix, prefixes)
			}

			program, err := ParseZQL("BEGIN; UPSERT " + kind + " { title: 'Registry Prefix Check' }; COMMIT;")
			if err != nil {
				t.Fatalf("ParseZQL(%s) failed: %v", kind, err)
			}
			exec := NewZQLExecutor(nil)
			receipt, err := exec.Execute(context.Background(), program)
			if err != nil {
				t.Fatalf("Execute(%s) failed: %v", kind, err)
			}
			if len(receipt.Receipts) != 1 {
				t.Fatalf("expected 1 receipt for %s, got %d", kind, len(receipt.Receipts))
			}
			gotID := receipt.Receipts[0].TargetID
			if !strings.HasPrefix(gotID, wantPrefix+"-") {
				t.Fatalf("ZQL-minted ID for %q = %q, want prefix %q-", kind, gotID, wantPrefix)
			}
		})
	}
}
