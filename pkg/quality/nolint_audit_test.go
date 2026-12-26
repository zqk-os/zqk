package quality

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var (
	nolintSpacedDirectiveRe = regexp.MustCompile(`^//[ \t]+nolint(?::|[ \t]*//|[ \t]*$)`)
	nolintLinterListRe      = regexp.MustCompile(`^[a-zA-Z0-9_-]+(,[a-zA-Z0-9_-]+)*$`)
)

type nolintViolation struct {
	File      string
	Line      int
	Directive string
	Reason    string
}

type golangciNolintConfig struct {
	Linters struct {
		Enable   []string `yaml:"enable"`
		Settings struct {
			Nolintlint struct {
				RequireExplanation bool `yaml:"require-explanation"`
				RequireSpecific    bool `yaml:"require-specific"`
			} `yaml:"nolintlint"`
		} `yaml:"settings"`
	} `yaml:"linters"`
}

func inspectNolintComment(text string) (string, bool) {
	if nolintSpacedDirectiveRe.MatchString(text) {
		return "directive must not contain leading space before nolint", true
	}
	if !strings.HasPrefix(text, "//nolint") {
		return "", false
	}
	rest := strings.TrimPrefix(text, "//nolint")
	if rest != "" && rest[0] != ':' && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '/' {
		return "", false
	}
	if !strings.HasPrefix(rest, ":") {
		return "directive must specify explicit linter name(s) after //nolint:", true
	}
	afterColon := strings.TrimPrefix(rest, ":")
	lintersPart := afterColon
	trailingPart := ""
	if idx := strings.IndexAny(afterColon, " \t/"); idx >= 0 {
		lintersPart = afterColon[:idx]
		trailingPart = strings.TrimSpace(afterColon[idx:])
	}
	if !nolintLinterListRe.MatchString(lintersPart) {
		return "directive must specify valid comma-separated linter name(s) after //nolint:", true
	}
	if !strings.HasPrefix(trailingPart, "//") {
		return "directive must include a trailing rationale comment (// <explanation>)", true
	}
	explanation := strings.TrimSpace(strings.TrimPrefix(trailingPart, "//"))
	if explanation == "" {
		return "directive trailing rationale comment must not be empty", true
	}
	return "", false
}

func auditNolintSource(filename string, src []byte) ([]nolintViolation, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	var violations []nolintViolation
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if reason, bad := inspectNolintComment(comment.Text); bad {
				violations = append(violations, nolintViolation{
					File:      filename,
					Line:      fset.Position(comment.Pos()).Line,
					Directive: comment.Text,
					Reason:    reason,
				})
			}
		}
	}
	return violations, nil
}

func auditNolintTree(root string, dirs []string) ([]nolintViolation, int, error) {
	var violations []nolintViolation
	scanned := 0
	for _, dir := range dirs {
		target := filepath.Join(root, dir)
		if _, err := fileutil.Stat(target); err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return nil, scanned, fmt.Errorf("stat %s: %w", target, err)
		}
		err := filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "vendor" || name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return relErr
			}
			src, readErr := fileutil.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			scanned++
			fileViolations, parseErr := auditNolintSource(filepath.ToSlash(rel), src)
			if parseErr != nil {
				return parseErr
			}
			violations = append(violations, fileViolations...)
			return nil
		})
		if err != nil {
			return nil, scanned, err
		}
	}
	return violations, scanned, nil
}

func verifyGolangciNolintConfig(configPath string) error {
	raw, err := fileutil.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", configPath, err)
	}
	var cfg golangciNolintConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("parse %s: %w", configPath, err)
	}
	if !slices.Contains(cfg.Linters.Enable, "nolintlint") {
		return fmt.Errorf("%s must enable nolintlint under linters.enable", configPath)
	}
	if !cfg.Linters.Settings.Nolintlint.RequireExplanation {
		return fmt.Errorf("%s must set linters.settings.nolintlint.require-explanation: true", configPath)
	}
	if !cfg.Linters.Settings.Nolintlint.RequireSpecific {
		return fmt.Errorf("%s must set linters.settings.nolintlint.require-specific: true", configPath)
	}
	return nil
}

func TestNolintAudit_StaticFloor(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "../.."))

	if err := verifyGolangciNolintConfig(filepath.Join(root, ".golangci.yml")); err != nil {
		t.Fatalf("golangci config check failed: %v", err)
	}

	violations, scanned, err := auditNolintTree(root, []string{"pkg", "cmd", "internal"})
	if err != nil {
		t.Fatalf("auditNolintTree failed: %v", err)
	}
	if scanned == 0 {
		t.Fatalf("expected non-zero scanned Go source files under %s", root)
	}
	if len(violations) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "found %d unjustified non-test //nolint directive(s):\n", len(violations))
		for _, v := range violations {
			fmt.Fprintf(&b, "  - %s:%d: %s (%s)\n", v.File, v.Line, v.Directive, v.Reason)
		}
		t.Fatal(b.String())
	}
}

func TestNolintAudit_NegativeBoundaries(t *testing.T) {
	cases := []struct {
		name           string
		snippet        string
		wantViolations int
	}{
		{
			name:           "bare_nolint_rejected",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 //nolint\n}\n",
			wantViolations: 1,
		},
		{
			name:           "missing_explanation_rejected",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 //nolint:gosec\n}\n",
			wantViolations: 1,
		},
		{
			name:           "whitespace_only_explanation_rejected",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 //nolint:errcheck //   \n}\n",
			wantViolations: 1,
		},
		{
			name:           "leading_space_directive_rejected",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 // nolint:gosec // workspace-confined file path\n}\n",
			wantViolations: 1,
		},
		{
			name:           "valid_single_linter_with_explanation_accepted",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 //nolint:gosec // workspace-confined file path\n}\n",
			wantViolations: 0,
		},
		{
			name:           "valid_multi_linter_with_explanation_accepted",
			snippet:        "package sample\nfunc f() {\n\t_ = 1 //nolint:errcheck,gosec // best-effort status file update\n}\n",
			wantViolations: 0,
		},
		{
			name:           "string_literal_containing_nolint_ignored",
			snippet:        "package sample\nconst marker = \"//nolint:gosec\"\n",
			wantViolations: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := auditNolintSource("synthetic.go", []byte(tc.snippet))
			if err != nil {
				t.Fatalf("auditNolintSource returned error: %v", err)
			}
			if len(violations) != tc.wantViolations {
				t.Fatalf("got %d violations, want %d: %+v", len(violations), tc.wantViolations, violations)
			}
		})
	}

	t.Run("hermetic_tree_skips_test_files_and_catches_prod", func(t *testing.T) {
		tmpDir := t.TempDir()
		pkgDir := filepath.Join(tmpDir, "pkg", "sample")
		if err := fileutil.EnsureDir(pkgDir); err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}
		prodFile := filepath.Join(pkgDir, "prod.go")
		if err := fileutil.WriteFile(prodFile, []byte("package sample\nfunc f() { _ = 1 } //nolint:gosec\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write prod.go: %v", err)
		}
		testFile := filepath.Join(pkgDir, "prod_test.go")
		if err := fileutil.WriteFile(testFile, []byte("package sample\nfunc g() { _ = 1 } //nolint:gosec\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write prod_test.go: %v", err)
		}

		violations, scanned, err := auditNolintTree(tmpDir, []string{"pkg"})
		if err != nil {
			t.Fatalf("auditNolintTree: %v", err)
		}
		if scanned != 1 {
			t.Fatalf("expected 1 non-test Go file scanned, got %d", scanned)
		}
		if len(violations) != 1 {
			t.Fatalf("expected 1 violation from prod.go, got %+v", violations)
		}
	})

	t.Run("golangci_config_missing_gate_rejected", func(t *testing.T) {
		tmpDir := t.TempDir()
		badCfg := filepath.Join(tmpDir, ".golangci.yml")
		if err := fileutil.WriteFile(badCfg, []byte("version: \"2\"\nlinters:\n  enable:\n    - gosec\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write bad config: %v", err)
		}
		if err := verifyGolangciNolintConfig(badCfg); err == nil {
			t.Fatalf("expected error for config missing nolintlint")
		}
	})
}
