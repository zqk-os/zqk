package vet

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeHermeticCEFDoc(t *testing.T, content string) string {
	t.Helper()
	root := t.TempDir()
	docPath := filepath.Join(root, filepath.FromSlash(cefFollowUpDocRelPath))
	if err := fileutil.MkdirAll(filepath.Dir(docPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir quality dir: %v", err)
	}
	if err := fileutil.WriteFile(docPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write cef doc: %v", err)
	}
	return root
}

func validHermeticCEFDoc() string {
	return strings.Join([]string{
		"# CEF follow-up inventory for v0.15",
		"",
		"## Summary",
		"",
		"| Disposition | Count |",
		"| --- | ---: |",
		"| Applied | 2 |",
		"| Still open | 1 |",
		"| Intentionally deferred | 1 |",
		"| Total | 4 |",
		"",
		"## Inventory: F-ARCH",
		"",
		"| ID | Recommendation | Disposition | Evidence |",
		"| --- | --- | --- | --- |",
		"| F-ARCH-001 | First item | Applied | Done. |",
		"| F-ARCH-002 | Second item | Intentionally deferred | Deferred. |",
		"",
		"## Inventory: F-SEC",
		"",
		"| ID | Recommendation | Disposition | Evidence |",
		"| --- | --- | --- | --- |",
		"| F-SEC-001 | Third item | Applied | Done. |",
		"| F-SEC-002 | Fourth item | Still open | Open. |",
	}, "\n")
}

func TestCEFSummaryParity_StaticFloor_CheckIDAndLiveDocsSuite(t *testing.T) {
	if checkIDCEFSummaryParity != "doc/cef_summary_parity" {
		t.Fatalf("checkIDCEFSummaryParity = %q, want %q", checkIDCEFSummaryParity, "doc/cef_summary_parity")
	}

	root := writeHermeticCEFDoc(t, validHermeticCEFDoc())
	cfg := &GatesConfig{}
	cfg.DocScrutiny.Enabled = true
	cfg.DocScrutiny.CheckPackageREADMECatalog = false

	findings, err := CheckDocumentationQuality(root, cfg)
	if err != nil {
		t.Fatalf("CheckDocumentationQuality: %v", err)
	}
	for _, f := range findings {
		if f.CheckID == checkIDCEFSummaryParity {
			t.Fatalf("unexpected %s finding on valid hermetic doc: %#v", checkIDCEFSummaryParity, f)
		}
	}

	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	liveFindings := checkCEFFollowUpSummaryParity(repoRoot)
	if len(liveFindings) != 0 {
		t.Fatalf("live repository CEF doc failed parity check with %d findings: %#v", len(liveFindings), liveFindings)
	}
}

func TestCEFSummaryParity_OperationalDynamicProof(t *testing.T) {
	t.Run("missing CEF doc returns nil gracefully", func(t *testing.T) {
		root := t.TempDir()
		if findings := checkCEFFollowUpSummaryParity(root); len(findings) != 0 {
			t.Fatalf("missing CEF doc findings = %#v, want empty", findings)
		}
	})

	t.Run("valid hermetic CEF doc passes with zero findings", func(t *testing.T) {
		root := writeHermeticCEFDoc(t, validHermeticCEFDoc())
		if findings := checkCEFFollowUpSummaryParity(root); len(findings) != 0 {
			t.Fatalf("valid CEF doc findings = %#v, want empty", findings)
		}
	})

	t.Run("valid hermetic CEF doc without Total row passes", func(t *testing.T) {
		content := strings.ReplaceAll(validHermeticCEFDoc(), "| Total | 4 |\n", "")
		root := writeHermeticCEFDoc(t, content)
		if findings := checkCEFFollowUpSummaryParity(root); len(findings) != 0 {
			t.Fatalf("valid CEF doc without Total findings = %#v, want empty", findings)
		}
	})
}

func TestCEFSummaryParity_NegativeAdversarialBoundaries(t *testing.T) {
	cases := []struct {
		name           string
		content        string
		wantSubstrings []string
	}{
		{
			name:           "mismatched Applied count",
			content:        strings.Replace(validHermeticCEFDoc(), "| Applied | 2 |", "| Applied | 3 |", 1),
			wantSubstrings: []string{`"Applied"`, "summary declares 3", "inventory has 2"},
		},
		{
			name:           "mismatched Still open count",
			content:        strings.Replace(validHermeticCEFDoc(), "| Still open | 1 |", "| Still open | 0 |", 1),
			wantSubstrings: []string{`"Still open"`, "summary declares 0", "inventory has 1"},
		},
		{
			name:           "mismatched Intentionally deferred count",
			content:        strings.Replace(validHermeticCEFDoc(), "| Intentionally deferred | 1 |", "| Intentionally deferred | 2 |", 1),
			wantSubstrings: []string{`"Intentionally deferred"`, "summary declares 2", "inventory has 1"},
		},
		{
			name:           "mismatched Total count",
			content:        strings.Replace(validHermeticCEFDoc(), "| Total | 4 |", "| Total | 5 |", 1),
			wantSubstrings: []string{`"Total"`, "summary declares 5", "inventory has 4"},
		},
		{
			name: "duplicate finding ID in inventory",
			content: validHermeticCEFDoc() + "\n" +
				"| F-ARCH-001 | Duplicate entry | Applied | Duplicate. |\n",
			wantSubstrings: []string{"duplicate finding ID F-ARCH-001"},
		},
		{
			name: "duplicate summary row",
			content: strings.Replace(
				validHermeticCEFDoc(),
				"| Applied | 2 |",
				"| Applied | 2 |\n| Applied | 2 |",
				1,
			),
			wantSubstrings: []string{`duplicate summary row for "Applied"`},
		},
		{
			name:           "unexpected inventory disposition",
			content:        strings.Replace(validHermeticCEFDoc(), "| Still open | Open. |", "| Waived | Waived. |", 1),
			wantSubstrings: []string{`unexpected disposition "Waived" for finding F-SEC-002`},
		},
		{
			name: "missing Summary heading",
			content: strings.Join([]string{
				"# CEF follow-up inventory",
				"## Inventory: F-ARCH",
				"| ID | Recommendation | Disposition | Evidence |",
				"| --- | --- | --- | --- |",
				"| F-ARCH-001 | First item | Applied | Done. |",
			}, "\n"),
			wantSubstrings: []string{`missing "## Summary" section`},
		},
		{
			name:           "missing required summary row",
			content:        strings.Replace(validHermeticCEFDoc(), "| Still open | 1 |\n", "", 1),
			wantSubstrings: []string{`missing summary row for "Still open"`},
		},
		{
			name:           "non-numeric summary count",
			content:        strings.Replace(validHermeticCEFDoc(), "| Applied | 2 |", "| Applied | two |", 1),
			wantSubstrings: []string{`invalid summary count "two" for "Applied"`},
		},
		{
			name:           "unexpected summary disposition label",
			content:        strings.Replace(validHermeticCEFDoc(), "| Total | 4 |", "| Waived | 0 |\n| Total | 4 |", 1),
			wantSubstrings: []string{`unexpected summary disposition "Waived"`},
		},
		{
			name:           "malformed summary row too few columns",
			content:        strings.Replace(validHermeticCEFDoc(), "| Total | 4 |", "| BrokenRow |\n| Total | 4 |", 1),
			wantSubstrings: []string{"malformed summary table row"},
		},
		{
			name:           "malformed inventory row too few columns",
			content:        validHermeticCEFDoc() + "\n| F-DOC-099 | Missing cols |\n",
			wantSubstrings: []string{"malformed inventory row for F-DOC-099"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := writeHermeticCEFDoc(t, tc.content)
			cfg := &GatesConfig{}
			cfg.DocScrutiny.Enabled = true
			cfg.DocScrutiny.CheckPackageREADMECatalog = false

			findings, err := CheckDocumentationQuality(root, cfg)
			if err != nil {
				t.Fatalf("CheckDocumentationQuality: %v", err)
			}

			var parityFindings []Finding
			for _, f := range findings {
				if f.CheckID == checkIDCEFSummaryParity {
					if f.Severity != SeverityError || f.Suite != suiteDocs || f.File != cefFollowUpDocRelPath {
						t.Fatalf("unexpected finding metadata: %#v", f)
					}
					parityFindings = append(parityFindings, f)
				}
			}
			if len(parityFindings) == 0 {
				t.Fatalf("expected %s finding for case %q, got none (all findings: %#v)", checkIDCEFSummaryParity, tc.name, findings)
			}

			joined := make([]string, 0, len(parityFindings))
			for _, f := range parityFindings {
				joined = append(joined, f.Message)
			}
			combined := strings.Join(joined, "\n")
			for _, sub := range tc.wantSubstrings {
				if !strings.Contains(combined, sub) {
					t.Fatalf("expected finding message containing %q, got %q", sub, combined)
				}
			}
		})
	}
}

func TestCEFSummaryParity_UnreadableFileAndOversizedLineFailClosed(t *testing.T) {
	t.Run("directory at CEF doc path fails closed", func(t *testing.T) {
		root := t.TempDir()
		docPath := filepath.Join(root, filepath.FromSlash(cefFollowUpDocRelPath))
		if err := fileutil.MkdirAll(docPath, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir doc path as dir: %v", err)
		}

		findings := checkCEFFollowUpSummaryParity(root)
		if len(findings) != 1 {
			t.Fatalf("expected 1 finding for unreadable path, got %#v", findings)
		}
		if findings[0].CheckID != checkIDCEFSummaryParity || findings[0].Severity != SeverityError {
			t.Fatalf("unexpected finding: %#v", findings[0])
		}
		if !strings.Contains(findings[0].Message, "failed to read CEF follow-up inventory") {
			t.Fatalf("unexpected message: %q", findings[0].Message)
		}
	})

	t.Run("oversized scanner line fails closed", func(t *testing.T) {
		oversized := strings.Repeat("a", docScannerMaxBuf+1)
		findings := validateCEFFollowUpSummaryParity(oversized)
		if len(findings) != 1 {
			t.Fatalf("expected 1 finding for oversized line, got %#v", findings)
		}
		if !strings.Contains(findings[0].Message, "failed to scan CEF follow-up inventory") {
			t.Fatalf("unexpected message: %q", findings[0].Message)
		}
	})

	t.Run("empty cells helper returns false for separator check", func(t *testing.T) {
		if isMarkdownSeparatorRow(nil) {
			t.Fatal("isMarkdownSeparatorRow(nil) = true, want false")
		}
	})
}
