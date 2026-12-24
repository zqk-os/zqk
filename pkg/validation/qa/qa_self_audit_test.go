// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"crypto/x509"
	"encoding/pem"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestQASelfAudit_StaticFloorInvariant enforces zero blocking ASTAuditor findings
// across every production .go file in pkg/validation/qa and this self-audit test file.
func TestQASelfAudit_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	qaDir := "."
	entries, err := fileutil.ReadDir(qaDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) failed: %v", qaDir, err)
	}

	var prodFiles []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		prodFiles = append(prodFiles, name)
	}

	if len(prodFiles) < 10 {
		t.Fatalf("expected at least 10 production .go files in pkg/validation/qa, got %d", len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, "qa_self_audit_test.go")
	sort.Strings(auditTargets)

	auditor := NewASTAuditor()
	for _, relName := range auditTargets {
		absPath, absErr := filepath.Abs(relName)
		if absErr != nil {
			t.Fatalf("filepath.Abs(%s) failed: %v", relName, absErr)
		}
		violations, auditErr := auditor.AuditFile(absPath)
		if auditErr != nil {
			t.Fatalf("AuditFile(%s) failed: %v", relName, auditErr)
		}
		for _, v := range violations {
			if isBlockingASTSeverity(v.Severity) {
				t.Errorf("unwanted blocking AST finding in %s [%s/%s] %s: %s", relName, v.Severity, v.Type, v.Pos, v.Message)
			}
		}
	}
}

// TestQASelfAudit_OperationalDynamicProof verifies refactored deliverable extraction
// and PEM public key decoding preserve exact operational behavior.
func TestQASelfAudit_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	t.Run("ExtractArtifactListAndMapExtraction", verifyArtifactListExtraction)
	t.Run("GetAuditorPublicKeyHexDecodesPEMBlocks", verifyAuditorPublicKeyPEMDecoding)
}

func verifyArtifactListExtraction(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		input any
		want  []string
	}{
		{
			name:  "trimmed string",
			input: " pkg/validation/qa/deliverables.go ",
			want:  []string{"pkg/validation/qa/deliverables.go"},
		},
		{
			name:  "string slice",
			input: []string{"pkg/a.go", "  pkg/b.go ", ""},
			want:  []string{"pkg/a.go", "pkg/b.go"},
		},
		{
			name: "mixed any slice",
			input: []any{
				" pkg/one.go ",
				map[string]any{
					"path":     "pkg/two.go",
					"artifact": " pkg/three.go ",
					"file":     "pkg/four.go",
				},
				map[any]any{
					"path": "pkg/five.go",
					123:    "ignored.go",
				},
				42,
			},
			want: []string{"pkg/one.go", "pkg/two.go", "pkg/three.go", "pkg/four.go", "pkg/five.go"},
		},
		{
			name: "typed map with changed_paths",
			input: map[string]any{
				objects.FieldKeyChangedPaths: []string{"pkg/changed.go"},
				"path":                       "pkg/primary.go",
				"artifact":                   " ",
				"file":                       123,
			},
			want: []string{"pkg/changed.go", "pkg/primary.go"},
		},
		{
			name: "untyped map",
			input: map[any]any{
				"artifact": " pkg/untyped.go ",
			},
			want: []string{"pkg/untyped.go"},
		},
	}

	for _, tc := range cases {
		got := ExtractArtifactList(tc.input)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: ExtractArtifactList() = %v, want %v", tc.name, got, tc.want)
		}
	}

	directMap := map[string]any{
		"path":     "pkg/direct_path.go",
		"artifact": "pkg/direct_artifact.go",
		"file":     "pkg/direct_file.go",
	}
	wantDirect := []string{"pkg/direct_path.go", "pkg/direct_artifact.go", "pkg/direct_file.go"}
	if gotDirect := extractPathsFromMap(directMap); !reflect.DeepEqual(gotDirect, wantDirect) {
		t.Errorf("extractPathsFromMap() = %v, want %v", gotDirect, wantDirect)
	}
}

func verifyAuditorPublicKeyPEMDecoding(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	privPath := filepath.Join(tmpDir, "auditor.priv")
	signer, err := NewAuditorSigner(privPath)
	if err != nil {
		t.Fatalf("NewAuditorSigner failed: %v", err)
	}

	gotFromPriv, err := GetAuditorPublicKeyHex(privPath)
	if err != nil {
		t.Fatalf("GetAuditorPublicKeyHex(priv) failed: %v", err)
	}
	if gotFromPriv != signer.PublicKey() {
		t.Fatalf("GetAuditorPublicKeyHex(priv) = %q, want %q", gotFromPriv, signer.PublicKey())
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&signer.PrivateKey().PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey failed: %v", err)
	}
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})
	pubPath := filepath.Join(tmpDir, "auditor.pub.pem")
	if err := fileutil.WriteFile(pubPath, pubPEM, paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile(pub) failed: %v", err)
	}

	gotFromPub, err := GetAuditorPublicKeyHex(pubPath)
	if err != nil {
		t.Fatalf("GetAuditorPublicKeyHex(pub) failed: %v", err)
	}
	if gotFromPub != signer.PublicKey() {
		t.Fatalf("GetAuditorPublicKeyHex(pub) = %q, want %q", gotFromPub, signer.PublicKey())
	}
}

// TestQASelfAudit_NegativeAdversarialBoundary proves ASTAuditor rules were not weakened
// by verifying temp files with known defects still trigger blocking violations.
func TestQASelfAudit_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error discard",
			fileName: "neg_swallowed_err.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc work() error { return nil }\n\nfunc discard() {\n\t_ = work()\n}\n",
		},
		{
			name:     "oversized function",
			fileName: "neg_oversized_func.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
		},
		{
			name:     "verbose map extraction",
			fileName: "neg_map_extract.go",
			wantType: "abstraction_violation",
			src:      "package neg\n\nfunc pick(m map[string]any, key string) string {\n\tif val, ok := m[key].(string); ok && val != \"\" {\n\t\treturn val\n\t}\n\treturn \"\"\n}\n",
		},
	}

	auditor := NewASTAuditor()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpFile := filepath.Join(t.TempDir(), tc.fileName)
			if err := fileutil.WriteFile(tmpFile, []byte(tc.src), paths.FilePerm644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", tc.fileName, err)
			}
			violations, err := auditor.AuditFile(tmpFile)
			if err != nil {
				t.Fatalf("AuditFile(%s) failed: %v", tc.fileName, err)
			}
			for _, v := range violations {
				if v.Type == tc.wantType && isBlockingASTSeverity(v.Severity) {
					return
				}
			}
			t.Fatalf("expected blocking %s violation for %s, got %+v", tc.wantType, tc.name, violations)
		})
	}
}

func buildOversizedFunctionFixture(bodyLines int) string {
	var b strings.Builder
	b.WriteString("package neg\n\nfunc tooLong() int {\n\tsum := 0\n")
	for i := 0; i < bodyLines; i++ {
		b.WriteString("\tsum++\n")
	}
	b.WriteString("\treturn sum\n}\n")
	return b.String()
}
