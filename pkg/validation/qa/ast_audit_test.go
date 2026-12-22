package qa

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuditSingletonLock(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../daemon/singleton/lock.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}

func TestAuditDiscoveryGo(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../systemcheck/asynccheck/discovery.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		t.Logf("[%s] %s: %s", v.Severity, v.Pos, v.Message)
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}

func TestAuditAutoRemedy(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../system/auto_remedy.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}

func TestAuditRpcGenerated(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../graph/rpcpool/rpc_generated.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}

func TestAuditSupervisorGo(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../daemon/overseer/supervisor.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}
func TestAuditSwarmRun(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../../cmd/zqk/swarm/run.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		t.Logf("[%s] %s: %s", v.Severity, v.Pos, v.Message)
		if v.Severity == "high" || v.Severity == "medium" {
			t.Errorf("unwanted AST violation [%s] %s: %s", v.Severity, v.Pos, v.Message)
		}
	}
}

func TestASTAuditor_AuditFile(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	testCases := []struct {
		name          string
		code          string
		expectedTypes []string
	}{
		{
			name: "Clean Code",
			code: `package main
import "context"
func clean(ctx context.Context) error {
	return nil
}`,
			expectedTypes: nil,
		},
		{
			name: "Synthetic ConstMagic Constant Declaration",
			code: `package main
const ConstMagic1234abcd = "synthetic"
func clean() {}`,
			expectedTypes: []string{"code_quality_debt"},
		},
		{
			name: "Synthetic ConstMagic Identifier Reference",
			code: `package main
func bad() string {
	return ConstMagic1234abcd
}`,
			expectedTypes: []string{"code_quality_debt"},
		},
		{
			name: "Swallowed Error",
			code: `package main
func bad() {
	_, _ = someFunc()
}
func someFunc() (int, error) { return 0, nil }`,
			expectedTypes: []string{"error_handling_debt"},
		},
		{
			name: "Fmt Print Anti Pattern",
			code: `package main
import "fmt"
func log() {
	fmt.Println("logging")
}`,
			expectedTypes: []string{"policy_violation"},
		},
		{
			name: "Fmt Fprintf os.Stderr Anti Pattern",
			code: `package main
import (
	"fmt"
)
func log() {
	fmt.Fprintf(os.Stderr, "error: %v", "bad")
}`,
			expectedTypes: []string{"policy_violation"},
		},
		{
			name: "Fmt Fprintf to buffer is allowed",
			code: `package main
import (
	"bytes"
	"fmt"
)
func log() {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "ok: %v", "good")
}`,
			expectedTypes: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpDir := t.TempDir()
			path := filepath.Join(tmpDir, "test.go")
			if err := fileutil.WriteStandardFile(path, []byte(tc.code)); err != nil {
				t.Fatalf("Failed to write test file: %v", err)
			}
			violations, err := auditor.AuditFile(path)
			if err != nil {
				t.Fatalf("AuditFile failed: %v", err)
			}

			if len(violations) != len(tc.expectedTypes) {
				t.Fatalf("Expected %d violations, got %d", len(tc.expectedTypes), len(violations))
			}

			for i, v := range violations {
				if v.Type != tc.expectedTypes[i] {
					t.Errorf("Expected violation type %q at index %d, got %q", tc.expectedTypes[i], i, v.Type)
				}
			}
		})
	}
}

func TestAuditStudioInbox(t *testing.T) {
	auditor := NewASTAuditor()
	violations, err := auditor.AuditFile("../../studio/inbox.go")
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}
	for _, v := range violations {
		t.Logf("Violation in inbox.go: %s:%d:%d [%s] %s", v.Pos.Filename, v.Pos.Line, v.Pos.Column, v.Type, v.Message)
	}
	if len(violations) > 0 {
		t.Fatalf("Found %d violations in inbox.go", len(violations))
	}
}

func TestASTAuditor_StructuralDuplication(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	t.Run("Identical Function Body Flagged", func(t *testing.T) {
		code := `package sample

func stepAlpha() int {
	a := 1
	b := 2
	c := a + b
	return c
}

func stepBeta() int {
	a := 1
	b := 2
	c := a + b
	return c
}
`
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "dup_body.go")
		if err := fileutil.WriteStandardFile(path, []byte(code)); err != nil {
			t.Fatalf("Failed to write file: %v", err)
		}

		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile failed: %v", err)
		}

		found := false
		for _, v := range violations {
			if v.Type == ViolationTypeDuplication {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("Expected %s violation for identical function bodies, got: %v", ViolationTypeDuplication, violations)
		}
	})

	t.Run("Subsequence Statement Duplication Flagged", func(t *testing.T) {
		code := `package sample

func runWorkerA() {
	setup()
	stepOne()
	stepTwo()
	stepThree()
	stepFour()
	teardownA()
}

func runWorkerB() {
	initB()
	stepOne()
	stepTwo()
	stepThree()
	stepFour()
	finalizeB()
}

func setup() {}
func stepOne() {}
func stepTwo() {}
func stepThree() {}
func stepFour() {}
func teardownA() {}
func initB() {}
func finalizeB() {}
`
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "dup_seq.go")
		if err := fileutil.WriteStandardFile(path, []byte(code)); err != nil {
			t.Fatalf("Failed to write file: %v", err)
		}

		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile failed: %v", err)
		}

		found := false
		for _, v := range violations {
			if v.Type == ViolationTypeDuplication {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("Expected %s violation for duplicated statement sequence, got: %v", ViolationTypeDuplication, violations)
		}
	})

	t.Run("Closure Duplication Flagged", func(t *testing.T) {
		spawnClosure := "go " + "func() {"
		code := "package sample\n\nfunc startWorkerOne(done func(), onPanic func(any)) {\n\t" + spawnClosure + `
		SetGoroutineLabel("worker_one", "processing")
		defer done()
		defer func() {
			if r := recover(); r != nil {
				handlePanic(onPanic, r)
			}
		}()
		runOne()
	}()
}

func startWorkerTwo(done func(), onPanic func(any)) {
	` + spawnClosure + `
		SetGoroutineLabel("worker_two", "processing")
		defer done()
		defer func() {
			if r := recover(); r != nil {
				handlePanic(onPanic, r)
			}
		}()
		runTwo()
	}()
}

func SetGoroutineLabel(name, purpose string) {}
func handlePanic(onPanic func(any), r any) {}
func runOne() {}
func runTwo() {}
`
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "dup_closure.go")
		if err := fileutil.WriteStandardFile(path, []byte(code)); err != nil {
			t.Fatalf("Failed to write file: %v", err)
		}

		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile failed: %v", err)
		}

		found := false
		for _, v := range violations {
			if v.Type == ViolationTypeDuplication {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("Expected %s violation for duplicated closure statements, got: %v", ViolationTypeDuplication, violations)
		}
	})

	t.Run("Distinct Functions Not Flagged", func(t *testing.T) {
		code := `package sample

func calculateArea(w, h int) int {
	return w * h
}

func calculateVolume(w, h, d int) int {
	area := calculateArea(w, h)
	return area * d
}
`
		tmpDir := t.TempDir()
		path := filepath.Join(tmpDir, "distinct.go")
		if err := fileutil.WriteStandardFile(path, []byte(code)); err != nil {
			t.Fatalf("Failed to write file: %v", err)
		}

		violations, err := auditor.AuditFile(path)
		if err != nil {
			t.Fatalf("AuditFile failed: %v", err)
		}

		for _, v := range violations {
			if v.Type == ViolationTypeDuplication {
				t.Fatalf("Unexpected duplication violation on distinct functions: %v", v)
			}
		}
	})
}

func TestAuditQASurfacesCleanliness(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	files := []string{
		"service.go",
		"gate.go",
		"helpers.go",
		"ast_audit.go",
		"ast_audit_duplication.go",
	}

	for _, file := range files {
		violations, err := auditor.AuditFile(file)
		if err != nil {
			t.Fatalf("AuditFile failed for %s: %v", file, err)
		}
		for _, v := range violations {
			if v.Type == ViolationTypeDuplication {
				t.Fatalf("Found unexpected duplication violation in %s: %s", file, v.Message)
			}
		}
	}
}

func TestASTAuditor_MapKeyReferenceDrift(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()
	tmpDir := t.TempDir()

	code := `package sample

var KnownCommands = map[string]struct{}{
	"start":   {},
	"stop":    {},
	"restart": {},
}

func Handle(cmd string) string {
	if cmd == "start" {
		return "start"
	}
	if cmd == "stop" {
		return "stop"
	}
	return "unknown"
}
`
	path := filepath.Join(tmpDir, "sample.go")
	if err := fileutil.WriteStandardFile(path, []byte(code)); err != nil {
		t.Fatalf("Failed to write file: %v", err)
	}

	violations, err := auditor.AuditFile(path)
	if err != nil {
		t.Fatalf("AuditFile failed: %v", err)
	}

	found := false
	for _, v := range violations {
		if v.Type == ViolationTypeDuplication && len(v.Message) > 0 {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Expected map key drift violation in sample code, got: %v", violations)
	}
}

func TestASTAuditor_SignatureAwareSwallowedErrors(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	cases := []struct {
		name     string
		code     string
		wantDebt bool
	}{
		{
			name: "Positive_SameFileSliceHelperAllowed",
			code: `package sample
func run() string {
	root, _ := helperReturningSlice()
	return root
}
func helperReturningSlice() (string, []string) { return "ok", nil }
`,
			wantDebt: false,
		},
		{
			name: "Positive_SameFileBuiltinAndCompositeHelpersAllowed",
			code: `package sample
func run() {
	a, _ := helperBool()
	b, _ := helperMap()
	c, _ := helperChan()
	d, _ := helperFunc()
	e, _ := helperStruct()
	use(a, b, c, d, e)
}
func helperBool() (string, bool) { return "", true }
func helperMap() (string, map[string]int) { return "", nil }
func helperChan() (string, chan int) { return "", nil }
func helperFunc() (string, func()) { return "", nil }
func helperStruct() (string, struct{ x int }) { return "", struct{ x int }{} }
func use(...string) {}
`,
			wantDebt: false,
		},
		{
			name: "Negative_SameFileErrorHelperFlagged",
			code: `package sample
func run() string {
	val, _ := helperReturningError()
	return val
}
func helperReturningError() (string, error) { return "ok", nil }
`,
			wantDebt: true,
		},
		{
			name: "Negative_SameFileCustomNamedTypeFailsClosed",
			code: `package sample
type customResult struct{}
func run() string {
	val, _ := helperReturningCustomType()
	return val
}
func helperReturningCustomType() (string, customResult) { return "ok", customResult{} }
`,
			wantDebt: true,
		},
		{
			name: "Negative_SameFilePointerAndInterfaceFailClosed",
			code: `package sample
type item struct{}
func run() string {
	a, _ := helperReturningPtr()
	return a
}
func helperReturningPtr() (string, *item) { return "ok", nil }
`,
			wantDebt: true,
		},
		{
			name: "Negative_ExternalSelectorCallFailsClosed",
			code: `package sample
func run(pkg interface{ ExternalCall() (string, []string) }) string {
	val, _ := pkg.ExternalCall()
	return val
}
`,
			wantDebt: true,
		},
		{
			name: "Negative_SameFileMethodCallFailsClosed",
			code: `package sample
type repo struct{}
func (r *repo) helper() (string, []string) { return "ok", nil }
func run(r *repo) string {
	val, _ := r.helper()
	return val
}
`,
			wantDebt: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			violations, err := auditor.AuditSource(tc.name+".go", tc.code)
			if err != nil {
				t.Fatalf("AuditSource failed: %v", err)
			}
			hasDebt := false
			for _, v := range violations {
				if v.Type == "error_handling_debt" {
					hasDebt = true
					break
				}
			}
			if hasDebt != tc.wantDebt {
				t.Fatalf("error_handling_debt = %v, want %v (violations: %+v)", hasDebt, tc.wantDebt, violations)
			}
		})
	}
}

func TestASTAuditor_VetScanCacheFilesHaveZeroErrorHandlingDebt(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	targets := []string{
		"../../vet/scan_cache.go",
		"../../vet/scan_cache_test.go",
		"../../vet/runner.go",
	}
	for _, target := range targets {
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", target, err)
		}
		for _, v := range violations {
			if v.Type == "error_handling_debt" {
				t.Errorf("unexpected error_handling_debt in %s:%d: %s", target, v.Pos.Line, v.Message)
			}
		}
	}
}

func TestASTAuditor_ScanCacheAndVendorRegistryTestsZeroViolations(t *testing.T) {
	t.Parallel()
	auditor := NewASTAuditor()

	targets := []string{
		"../../vet/scan_cache_test.go",
		"../../vendorregistry/registry_test.go",
	}
	for _, target := range targets {
		violations, err := auditor.AuditFile(target)
		if err != nil {
			t.Fatalf("AuditFile(%s) failed: %v", target, err)
		}
		for _, v := range violations {
			if v.Severity == "error" || v.Severity == "high" || v.Severity == "medium" {
				t.Errorf("unexpected AST violation [%s/%s] %s:%d: %s", v.Severity, v.Type, target, v.Pos.Line, v.Message)
			}
		}
	}
}
