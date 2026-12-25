package testing

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	stdtesting "testing"

	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	boundaryToolEchoMap      = "boundary_echo_map"
	boundaryToolScalar       = "boundary_scalar"
	boundaryToolError        = "boundary_error"
	boundaryFieldStatus      = "status"
	boundaryFieldSecret      = "secret"
	boundaryYAMLInvalid      = "invalid: [unclosed"
	boundaryNonScenarioData  = "tests: not-a-list\nmeta_key: meta_val\n"
	boundaryInvalidRegex     = "[unclosed"
	boundaryMsgExpectedFail  = "expected failure"
	boundaryMsgUnexpectedErr = "unexpected error: %v"
)

type errWriter struct {
	err error
}

func (w errWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

type emptyMsgErr struct{}

func (emptyMsgErr) Error() string {
	return ""
}

func newBoundaryTestServer(t *stdtesting.T) *mcp.Server {
	t.Helper()
	server := newIsolatedTestServer(t)
	mcp.RegisterCommonTools(server)

	server.RegisterTool(boundaryToolEchoMap, "returns args as map", nil, func(_ context.Context, args map[string]any) (any, error) {
		out := make(map[string]any, len(args)+1)
		for k, v := range args {
			out[k] = v
		}
		if _, ok := out[boundaryFieldStatus]; !ok {
			out[boundaryFieldStatus] = "ok"
		}
		return out, nil
	})
	server.RegisterTool(boundaryToolScalar, "returns non-map scalar", nil, func(_ context.Context, _ map[string]any) (any, error) {
		return "scalar-result", nil
	})
	server.RegisterTool(boundaryToolError, "returns configured error", nil, func(_ context.Context, args map[string]any) (any, error) {
		mode, _ := args["mode"].(string)
		switch mode {
		case "empty":
			return nil, emptyMsgErr{}
		case "jsonrpc":
			return nil, &mcp.JSONRPCError{Code: -32602, Message: "invalid params"}
		case "elicitation":
			return nil, mcp.NewElicitationError("need input", nil)
		default:
			return nil, errors.New("boom error")
		}
	})
	return server
}

func newBoundaryExecutor(t *stdtesting.T) *ScenarioExecutor {
	t.Helper()
	return NewScenarioExecutor(newBoundaryTestServer(t))
}

func assertScenarioError(t *stdtesting.T, ex *ScenarioExecutor, sc *TestScenario, msg string) {
	t.Helper()
	if _, err := ex.RunScenario(sc); err == nil {
		t.Fatal(msg)
	}
}

func mustWriteYAMLFile(t *stdtesting.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBoundaryExecutor_SetupTestCleanupLifecycle(t *stdtesting.T) {
	t.Parallel()
	ex := newBoundaryExecutor(t)

	assertScenarioError(t, ex, &TestScenario{
		Name:  "setup-step-error",
		Setup: []TestStep{{Name: "bad-setup", Tool: boundaryToolError}},
	}, "expected setup step error")

	assertScenarioError(t, ex, &TestScenario{
		Name: "setup-validation-error",
		Setup: []TestStep{{
			Name:     "val-setup",
			Tool:     boundaryToolEchoMap,
			Expected: &TestExpectation{HasFields: []string{"missing"}},
		}},
	}, "expected setup validation error")

	fail := false
	res, err := ex.RunScenario(&TestScenario{
		Name: "setup-store-cleanup-warn",
		Setup: []TestStep{
			{Name: "seed", Tool: boundaryToolEchoMap, StoreResult: "seeded"},
		},
		Tests: []TestStep{
			{
				Name:      "use-seeded",
				Tool:      boundaryToolScalar,
				DependsOn: []string{"seeded"},
				Expected:  &TestExpectation{HasFields: []string{"ignored-for-scalar"}},
			},
			{
				Name:     "expected-failure-passes",
				Tool:     boundaryToolError,
				Args:     map[string]any{"mode": "jsonrpc"},
				Expected: &TestExpectation{Success: &fail},
			},
		},
		Cleanup: []TestStep{
			{Name: "cleanup-err", Tool: boundaryToolError},
		},
	})
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	if len(res.CleanupResults) != 1 || res.CleanupResults[0].Success {
		t.Fatalf("expected failed cleanup result, got %#v", res.CleanupResults)
	}
}

func TestBoundaryExecutor_FailureAndProcessorSkipBranches(t *stdtesting.T) {
	t.Parallel()
	server := newBoundaryTestServer(t)
	ex := NewScenarioExecutor(server)

	fail := false
	assertScenarioError(t, ex, &TestScenario{
		Name: "expected-failure-validation-fails",
		Tests: []TestStep{{
			Name: "fail-mismatch",
			Tool: boundaryToolError,
			Expected: &TestExpectation{
				Success: &fail,
				Error:   &ErrorExpectation{Message: "different-message"},
			},
		}},
	}, "expected failure validation mismatch")

	assertScenarioError(t, ex, &TestScenario{
		Name:  "test-step-unexpected-error",
		Tests: []TestStep{{Name: "boom", Tool: boundaryToolError}},
	}, "expected test step failure")

	assertScenarioError(t, ex, &TestScenario{
		Name: "test-step-validation-fails",
		Tests: []TestStep{{
			Name:     "bad-fields",
			Tool:     boundaryToolEchoMap,
			Expected: &TestExpectation{HasFields: []string{"absent"}},
		}},
	}, "expected test step validation failure")

	skipEx := NewScenarioExecutorWithProcessor(server, &ResponseProcessorConfig{
		GlobalProcessor: ResponseProcessorFunc(func(r any, err error) (any, error, bool) {
			return r, err, false
		}),
	})
	res, err := skipEx.RunScenario(&TestScenario{
		Name: "processor-skips-validation",
		Tests: []TestStep{
			{
				Name:     "skipped-by-proc",
				Tool:     boundaryToolEchoMap,
				Expected: &TestExpectation{HasFields: []string{"absent"}},
			},
		},
	})
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	if len(res.StepResults) != 1 || !res.StepResults[0].Skipped {
		t.Fatalf("expected skipped step result, got %#v", res.StepResults)
	}
}

func TestBoundaryExecutor_ValidateStepErrorAndFields(t *stdtesting.T) {
	t.Parallel()
	ex := NewScenarioExecutor(newBoundaryTestServer(t))

	code := -32602
	wrongCode := -32000
	okTrue := true
	errCases := []struct {
		name    string
		exp     *TestExpectation
		res     StepResult
		wantErr bool
	}{
		{
			name:    "success mismatch",
			exp:     &TestExpectation{Success: &okTrue},
			res:     StepResult{Success: false},
			wantErr: true,
		},
		{
			name:    "expected error but got nil",
			exp:     &TestExpectation{Error: &ErrorExpectation{Message: "x"}},
			res:     StepResult{Success: true, Error: nil},
			wantErr: true,
		},
		{
			name:    "elicitation type mismatch",
			exp:     &TestExpectation{Error: &ErrorExpectation{Type: "elicitation"}},
			res:     StepResult{Error: errors.New("plain")},
			wantErr: true,
		},
		{
			name:    "non-elicitation type with empty error message",
			exp:     &TestExpectation{Error: &ErrorExpectation{Type: "validation"}},
			res:     StepResult{Error: emptyMsgErr{}},
			wantErr: true,
		},
		{
			name:    "non-elicitation type with non-empty message",
			exp:     &TestExpectation{Error: &ErrorExpectation{Type: "validation", Message: "boom"}},
			res:     StepResult{Error: errors.New("boom")},
			wantErr: false,
		},
		{
			name:    "invalid regex message mismatch",
			exp:     &TestExpectation{Error: &ErrorExpectation{Message: boundaryInvalidRegex}},
			res:     StepResult{Error: errors.New("other")},
			wantErr: true,
		},
		{
			name:    "valid regex message mismatch",
			exp:     &TestExpectation{Error: &ErrorExpectation{Message: "^abc$"}},
			res:     StepResult{Error: errors.New("xyz")},
			wantErr: true,
		},
		{
			name:    "code check on non-jsonrpc error",
			exp:     &TestExpectation{Error: &ErrorExpectation{Code: &code}},
			res:     StepResult{Error: errors.New("plain")},
			wantErr: true,
		},
		{
			name:    "code check mismatch on jsonrpc error",
			exp:     &TestExpectation{Error: &ErrorExpectation{Code: &wrongCode}},
			res:     StepResult{Error: &mcp.JSONRPCError{Code: code, Message: "m"}},
			wantErr: true,
		},
	}

	for _, tc := range errCases {
		err := ex.validateStepResult(&TestStep{Name: tc.name, Expected: tc.exp}, tc.res)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: got err=%v wantErr=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestBoundaryExecutor_FieldChecksAndValuesEqual(t *stdtesting.T) {
	t.Parallel()
	ex := NewScenarioExecutor(newBoundaryTestServer(t))

	if !ex.valuesEqual(nil, nil) || ex.valuesEqual(nil, "x") || ex.valuesEqual("x", nil) {
		t.Fatal("valuesEqual nil handling failed")
	}

	baseMap := map[string]any{boundaryFieldStatus: "ok", boundaryFieldSecret: "123", "opt": nil}
	fieldCases := []struct {
		name    string
		exp     *TestExpectation
		wantErr bool
	}{
		{"has_fields missing", &TestExpectation{HasFields: []string{"missing"}}, true},
		{"not_has_fields present", &TestExpectation{NotHasFields: []string{boundaryFieldSecret}}, true},
		{"equals missing", &TestExpectation{Equals: map[string]any{"missing": 1}}, true},
		{"equals mismatch", &TestExpectation{Equals: map[string]any{boundaryFieldStatus: "bad"}}, true},
		{"has_field missing", &TestExpectation{HasField: map[string]any{"missing": nil}}, true},
		{"has_field mismatch", &TestExpectation{HasField: map[string]any{boundaryFieldStatus: "bad"}}, true},
		{"has_field nil expectation passes", &TestExpectation{HasField: map[string]any{"opt": nil}}, false},
		{"matches missing", &TestExpectation{Matches: map[string]string{"missing": ".*"}}, true},
		{"matches invalid regex", &TestExpectation{Matches: map[string]string{boundaryFieldStatus: boundaryInvalidRegex}}, true},
		{"matches valid pass", &TestExpectation{Matches: map[string]string{boundaryFieldStatus: "^ok$"}}, false},
	}

	for _, tc := range fieldCases {
		err := ex.validateStepResultFields(tc.exp, baseMap)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: got err=%v wantErr=%v", tc.name, err, tc.wantErr)
		}
	}
}

func TestBoundaryProcessorRegistry_BuiltinNoop(t *stdtesting.T) {
	t.Parallel()
	proc, err := GetProcessor("noop")
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	res, outErr, cont := proc.ProcessResponse("payload", nil)
	if res != "payload" || outErr != nil || !cont {
		t.Fatalf("unexpected noop output: %v %v %v", res, outErr, cont)
	}
}

func newBoundaryLoader(t *stdtesting.T) (string, *ScenarioLoader) {
	t.Helper()
	dir := t.TempDir()
	return dir, NewScenarioLoader(dir)
}

func TestBoundaryLoader_StepImportsDataAndErrors(t *stdtesting.T) {
	t.Parallel()
	dir, loader := newBoundaryLoader(t)

	_ = mustWriteYAMLFile(t, dir, "step_args.yaml", "arg1: val1\n")
	_ = mustWriteYAMLFile(t, dir, "bad_data.yaml", boundaryYAMLInvalid)

	scBody := "name: phases\nsetup:\n  - name: s1\n    tool: t\n    import: step_args.yaml\ntests:\n  - name: t1\n    tool: t\n    import: step_args.yaml\ncleanup:\n  - name: c1\n    tool: t\n    import: step_args.yaml\n"
	scPath := mustWriteYAMLFile(t, dir, "all_phases.yaml", scBody)
	sc, err := loader.LoadScenario(scPath)
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	if sc.Setup[0].Args["arg1"] != "val1" || sc.Cleanup[0].Args["arg1"] != "val1" {
		t.Fatalf("expected step import merge in setup and cleanup: %#v", sc)
	}

	for _, badBody := range []string{
		"name: bad-setup\nsetup:\n  - name: s1\n    tool: t\n    import: missing.yaml\n",
		"name: bad-test\ntests:\n  - name: t1\n    tool: t\n    import: bad_data.yaml\n",
		"name: bad-cleanup\ncleanup:\n  - name: c1\n    tool: t\n    import: missing.yaml\n",
	} {
		p := mustWriteYAMLFile(t, dir, "bad_step.yaml", badBody)
		if _, err := loader.LoadScenario(p); err == nil {
			t.Fatalf("expected step import failure for:\n%s", badBody)
		}
	}
}

func TestBoundaryLoader_DataImportsAndScenarioMerge(t *stdtesting.T) {
	t.Parallel()
	dir, loader := newBoundaryLoader(t)

	_ = mustWriteYAMLFile(t, dir, "non_scenario.yaml", boundaryNonScenarioData)

	scData := mustWriteYAMLFile(t, dir, "use_data.yaml", "name: data\nimports:\n  - non_scenario.yaml\ntests: []\n")
	sc, err := loader.LoadScenario(scData)
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	vars, ok := sc.Variables.(map[string]any)
	if !ok || vars["meta_key"] != "meta_val" {
		t.Fatalf("expected merged variables, got %#v", sc.Variables)
	}

	scBadVars := mustWriteYAMLFile(t, dir, "bad_vars.yaml", "name: badvars\nvariables: scalar\nimports:\n  - non_scenario.yaml\ntests: []\n")
	if _, err := loader.LoadScenario(scBadVars); err == nil {
		t.Fatal("expected error when variables is not a map")
	}

	_ = mustWriteYAMLFile(t, dir, "child.yaml", "name: child\nvariables:\n  from_child: true\ntests: []\n")
	_ = mustWriteYAMLFile(t, dir, "broken_child.yaml", "name: broken\nimports:\n  - missing_nested.yaml\n")
	scMerge := mustWriteYAMLFile(t, dir, "merge_vars.yaml", "name: merge\nimports:\n  - child.yaml\ntests: []\n")
	merged, err := loader.LoadScenario(scMerge)
	if err != nil || merged.Variables == nil {
		t.Fatalf("expected imported variables merged: %v %#v", err, merged)
	}

	scMergeMap := mustWriteYAMLFile(t, dir, "merge_both_vars.yaml", "name: merge2\nvariables:\n  base: 1\nimports:\n  - child.yaml\ntests: []\n")
	mergedBoth, err := loader.LoadScenario(scMergeMap)
	if err != nil {
		t.Fatalf(boundaryMsgUnexpectedErr, err)
	}
	if bm, ok := mergedBoth.Variables.(map[string]any); !ok || bm["from_child"] != true || bm["base"] != 1 {
		t.Fatalf("expected combined variables map, got %#v", mergedBoth.Variables)
	}

	scBrokenParent := mustWriteYAMLFile(t, dir, "broken_parent.yaml", "name: bp\nimports:\n  - broken_child.yaml\n")
	if _, err := loader.LoadScenario(scBrokenParent); err == nil {
		t.Fatal("expected recursive import failure")
	}
}

func TestBoundaryBuilderWriterAndGenerator_EdgeCases(t *stdtesting.T) {
	t.Parallel()
	sb := &StepBuilder{step: &TestStep{}}
	sb.Arg("a", 1).Args(map[string]any{"b": 2})
	if sb.Build().Args["a"] != 1 || sb.Build().Args["b"] != 2 {
		t.Fatalf("lazy args init failed: %#v", sb.Build().Args)
	}

	var nilWriter *ScenarioWriter
	sc := &TestScenario{Name: "writer-edge"}
	if err := nilWriter.Write(sc, errWriter{err: errors.New("write fail")}); err == nil {
		t.Fatal("expected Write failure on failing io.Writer")
	}

	dir := t.TempDir()
	blockerFile := filepath.Join(dir, "not-a-dir")
	if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := nilWriter.WriteToFile(sc, filepath.Join(blockerFile, "sub.yaml")); err == nil {
		t.Fatal("expected WriteToFile MkdirAll failure")
	}
	if err := nilWriter.WriteToFile(sc, dir); err == nil || !strings.Contains(err.Error(), "failed to write file") {
		t.Fatalf("expected WriteStandardFile failure writing to directory path, got %v", err)
	}

	gen := NewLegacyScenarioGenerator(dir)
	if got := gen.generateFilename("Trailing - ", 0); got != "Trailing.yaml" {
		t.Fatalf("expected Trailing.yaml, got %s", got)
	}
	if err := gen.GenerateFromFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("expected GenerateFromFile missing file error")
	}
	badSpec := filepath.Join(dir, "bad_spec.yaml")
	if err := fileutil.WriteFile(badSpec, []byte(boundaryYAMLInvalid), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := gen.GenerateFromFile(badSpec); err == nil {
		t.Fatal("expected GenerateFromFile parse error")
	}
	if err := NewLegacyScenarioGenerator(blockerFile).GenerateFromSpecs([]ScenarioSpec{{Name: "fail"}}); err == nil {
		t.Fatal("expected GenerateFromSpecs WriteToFile failure")
	}
}
