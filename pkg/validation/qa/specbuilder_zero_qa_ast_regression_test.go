// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package qa

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_config_v1"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_lifecycle_v1"
	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
	"github.com/zqk-os/zqk/pkg/specbuilder/bootstrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	specBuilderMinProductionFiles = 340
	specBuilderRegressionTestRel  = "pkg/validation/qa/specbuilder_zero_qa_ast_regression_test.go"
)

// TestSpecBuilderZeroQAAST_StaticFloorInvariant walks every non-test .go file
// recursively under pkg/specbuilder plus this regression guard itself, enforcing
// the minimum production file floor and zero blocking ASTAuditor findings.
func TestSpecBuilderZeroQAAST_StaticFloorInvariant(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..", "..")
	specBuilderRoot := filepath.Join(repoRoot, "pkg", "specbuilder")

	var prodFiles []string
	walkErr := filepath.WalkDir(specBuilderRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			return relErr
		}
		prodFiles = append(prodFiles, filepath.ToSlash(rel))
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir(%s) failed: %v", specBuilderRoot, walkErr)
	}
	if len(prodFiles) < specBuilderMinProductionFiles {
		t.Fatalf("expected at least %d production .go files under pkg/specbuilder, got %d", specBuilderMinProductionFiles, len(prodFiles))
	}

	auditTargets := append([]string(nil), prodFiles...)
	auditTargets = append(auditTargets, specBuilderRegressionTestRel)
	sort.Strings(auditTargets)

	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, auditTargets)
}

// TestSpecBuilderZeroQAAST_OperationalDynamicProof exercises live refactored
// pkg/specbuilder generated builders, bootstrap capture round-trip, and ASTAuditor.
func TestSpecBuilderZeroQAAST_OperationalDynamicProof(t *testing.T) {
	t.Parallel()

	// 1. Chunked bldr_v2 spec builder preserves all fields.
	accountSpec := bldr_v2.NewAccountBuilder().Build()
	if accountSpec == nil || accountSpec.Ontology != "account" || len(accountSpec.Fields) == 0 {
		t.Fatalf("NewAccountBuilder().Build() returned invalid spec: %+v", accountSpec)
	}
	if _, ok := accountSpec.Fields["display_name"]; !ok {
		t.Fatal("NewAccountBuilder().Build() missing expected display_name field")
	}

	// 2. Chunked bldr_lifecycle_v1 builder preserves statuses and transitions.
	lc := bldr_lifecycle_v1.NewConvergenceSessionLifecycleBuilder().Build()
	if lc == nil || len(lc.Statuses) == 0 || len(lc.Transitions) == 0 {
		t.Fatalf("NewConvergenceSessionLifecycleBuilder().Build() returned incomplete lifecycle: %+v", lc)
	}

	// 3. Extracted bldr_config_v1 config builder marshals non-empty YAML.
	cfgYAML, err := bldr_config_v1.NewIdPrefixesConfigBuilder().Build()
	if err != nil {
		t.Fatalf("NewIdPrefixesConfigBuilder().Build() failed: %v", err)
	}
	if !strings.Contains(string(cfgYAML), "kind_to_prefixes") {
		t.Fatalf("NewIdPrefixesConfigBuilder().Build() missing kind_to_prefixes key")
	}

	// 4. Bootstrap capture SaveToFile/LoadFromFile preserves prefix categories.
	capture := &bootstrap.BootstrapCapture{
		Version:     bootstrap.BootstrapCaptureFormatVersion,
		ObjectSpecs: map[string][]byte{"demo.yaml": []byte("ontology: demo\n")},
		Lifecycles:  map[string][]byte{"demo_lifecycle.yaml": []byte("object_type: demo\n")},
		Profiles:    map[string][]byte{"demo_profile.yaml": []byte("kind: profile\n")},
		Configs:     map[string][]byte{"demo_config.yaml": []byte("version: 1.0.0\n")},
		Traits:      map[string][]byte{"demo_trait.yaml": []byte("name: demo\n")},
	}
	capturePath := filepath.Join(t.TempDir(), "bootstrap.yaml")
	if err := capture.SaveToFile(capturePath); err != nil {
		t.Fatalf("BootstrapCapture.SaveToFile failed: %v", err)
	}
	loaded, err := bootstrap.LoadFromFile(capturePath)
	if err != nil {
		t.Fatalf("bootstrap.LoadFromFile failed: %v", err)
	}
	if len(loaded.ObjectSpecs) != 1 || len(loaded.Lifecycles) != 1 || len(loaded.Profiles) != 1 || len(loaded.Configs) != 1 || len(loaded.Traits) != 1 {
		t.Fatalf("bootstrap round-trip lost categorized files: %+v", loaded)
	}

	// 5. Live ASTAuditor verifies key refactored codegen emitters stay blocking-clean.
	repoRoot := filepath.Join("..", "..", "..")
	assertZeroBlockingASTFindingsForRelPaths(t, NewASTAuditor(), repoRoot, []string{
		"pkg/specbuilder/builders/codegen.go",
		"pkg/specbuilder/lifecycle_builders/codegen.go",
		"pkg/specbuilder/config_builders/codegen.go",
	})
}

// TestSpecBuilderZeroQAAST_NegativeAdversarialBoundary verifies ASTAuditor remains
// fail-closed on synthetic swallowed error, long conditional chain, and oversized function fixtures.
func TestSpecBuilderZeroQAAST_NegativeAdversarialBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		fileName string
		wantType string
		src      string
	}{
		{
			name:     "swallowed error",
			fileName: "specbuilder_neg_swallow.go",
			wantType: "error_handling_debt",
			src:      "package neg\n\nfunc closeBody() error { return nil }\n\nfunc dropCloseErr() {\n\t_ = closeBody()\n}\n",
		},
		{
			name:     "long conditional chain",
			fileName: "specbuilder_neg_condchain.go",
			wantType: "abstraction_violation",
			src: "package neg\n\nfunc classify(x int) string {\n" +
				"\tif x == 1 {\n\t\treturn \"one\"\n" +
				"\t} else if x == 2 {\n\t\treturn \"two\"\n" +
				"\t} else if x == 3 {\n\t\treturn \"three\"\n" +
				"\t} else {\n\t\treturn \"other\"\n\t}\n}\n",
		},
		{
			name:     "oversized god function",
			fileName: "specbuilder_neg_godfunc.go",
			wantType: "abstraction_violation",
			src:      buildOversizedFunctionFixture(105),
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
