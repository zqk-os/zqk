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

func TestZQLExecutor_TechnicalDebtPrefixAndDryRunIDValidation(t *testing.T) {
	repoRoot := mutationRepoRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", repoRoot)
	t.Setenv("ZQK_TEST_ROOT", "")
	validation.ResetGlobalIDPrefixesConfig()
	t.Cleanup(validation.ResetGlobalIDPrefixesConfig)

	t.Run("upsert_technical_debt_without_id_mints_TDE_in_dry_run_and_commit", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			script     string
			wantStatus ReceiptStatus
			wantCount  int
		}{
			{
				name:       "dry_run",
				script:     "BEGIN TRANSACTION ISOLATION LEVEL dry_run; UPSERT technical_debt { title: 'Valid debt dry run' }; COMMIT;",
				wantStatus: ReceiptStatusDryRunValidated,
				wantCount:  0,
			},
			{
				name:       "commit",
				script:     "BEGIN; UPSERT technical_debt { title: 'Valid debt commit' }; COMMIT;",
				wantStatus: ReceiptStatusCommitted,
				wantCount:  1,
			},
			{
				name:       "mixed_case_kind_normalizes_and_mints_TDE",
				script:     "BEGIN; UPSERT Technical_Debt { title: 'Mixed case debt' }; COMMIT;",
				wantStatus: ReceiptStatusCommitted,
				wantCount:  1,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				program, err := ParseZQL(tc.script)
				if err != nil {
					t.Fatalf("ParseZQL failed: %v", err)
				}
				exec := NewZQLExecutor(nil)
				receipt, err := exec.Execute(context.Background(), program)
				if err != nil {
					t.Fatalf("Execute failed: %v", err)
				}
				if len(receipt.Receipts) != 1 {
					t.Fatalf("expected 1 receipt, got %d", len(receipt.Receipts))
				}
				r := receipt.Receipts[0]
				if r.Status != tc.wantStatus {
					t.Fatalf("receipt status = %q, want %q", r.Status, tc.wantStatus)
				}
				if r.TargetKind != "technical_debt" {
					t.Fatalf("target_kind = %q, want technical_debt", r.TargetKind)
				}
				if !strings.HasPrefix(r.TargetID, "TDE-") {
					t.Fatalf("minted target_id = %q, want TDE- prefix", r.TargetID)
				}
				if gotCount := exec.Engine().Count(context.Background()); gotCount != tc.wantCount {
					t.Fatalf("engine count = %d, want %d", gotCount, tc.wantCount)
				}
			})
		}
	})

	t.Run("invalid_explicit_TD_id_fails_dry_run_with_persistence_id_format_error", func(t *testing.T) {
		script := "BEGIN TRANSACTION ISOLATION LEVEL dry_run; UPSERT technical_debt { id: 'TD-1798294491477498000-8339528d', title: 'Invalid prefix debt' }; COMMIT;"
		program, err := ParseZQL(script)
		if err != nil {
			t.Fatalf("ParseZQL failed: %v", err)
		}
		exec := NewZQLExecutor(nil)
		receipt, err := exec.Execute(context.Background(), program)
		if err == nil {
			t.Fatalf("expected dry-run execution to fail for invalid TD- ID, got receipt=%+v", receipt)
		}
		if !strings.Contains(err.Error(), "invalid ID format for kind technical_debt: TD-1798294491477498000-8339528d") {
			t.Fatalf("expected persistence-matching ID format error, got: %v", err)
		}
		if !strings.Contains(err.Error(), "TDE-") {
			t.Fatalf("expected expected prefix TDE- in error, got: %v", err)
		}
		if receipt != nil {
			if receipt.Committed {
				t.Fatalf("expected Committed=false on failed dry-run")
			}
			for _, r := range receipt.Receipts {
				if r.Status == ReceiptStatusDryRunValidated {
					t.Fatalf("dry-run must never report %q on invalid ID format", ReceiptStatusDryRunValidated)
				}
			}
		}
		if gotCount := exec.Engine().Count(context.Background()); gotCount != 0 {
			t.Fatalf("engine count = %d, want 0", gotCount)
		}
	})
}
