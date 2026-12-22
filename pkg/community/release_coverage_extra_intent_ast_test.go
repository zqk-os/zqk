package community

import (
	"errors"
	"strings"
	"testing"
)

func TestReleaseCoverageExtraIntentCompilerPlans(t *testing.T) {
	compiler := NewIntentCompiler()
	if compiler.CompileCount() != 0 {
		t.Fatal("new compiler reported compilations")
	}

	input := `
GOAL "Ship \"release\"" -> STAGE build {
  STEP prepare "Prepare release";
  PARALLEL {
    STEP test DEPENDS_ON (prepare, prepare);
    STEP lint DEPENDS_ON prepare
  }
  STEP package THEN STEP publish
}
`
	plan, err := compiler.Compile(input)
	if err != nil {
		t.Fatalf("compile intent: %v", err)
	}
	if plan.Goal != `Ship "release"` {
		t.Fatalf("goal = %q", plan.Goal)
	}
	if compiler.CompileCount() != 1 {
		t.Fatalf("compile count = %d", compiler.CompileCount())
	}
	if len(plan.Steps) != 5 {
		t.Fatalf("steps = %v", plan.Steps)
	}
	if got := strings.Join(plan.Steps["test"].DependsOn, ","); got != "prepare" {
		t.Fatalf("test dependencies = %q", got)
	}
	tokens, err := compiler.Tokenize("STEP test DEPENDS_ON lint")
	if err != nil {
		t.Fatal(err)
	}
	parser := &intentParser{tokens: tokens, steps: map[string]*IntentASTNode{"test": {ID: "test", Kind: NodeKindStep, DependsOn: []string{"prepare"}}}}
	node, err := parser.parseSingleStep("")
	if err != nil || node != nil {
		t.Fatalf("duplicate dependency declaration = %+v, err %v", node, err)
	}
	if got := strings.Join(parser.steps["test"].DependsOn, ","); got != "prepare,lint" {
		t.Fatalf("merged dependencies = %q", got)
	}
	if got := strings.Join(plan.Steps["publish"].DependsOn, ","); got != "package" {
		t.Fatalf("publish dependencies = %q", got)
	}
	if plan.Steps["prepare"].Label != "Prepare release" {
		t.Fatalf("prepare label = %q", plan.Steps["prepare"].Label)
	}
	if len(plan.Stages) != 2 || strings.Join(plan.Stages[0].StepIDs, ",") != "package,prepare" || strings.Join(plan.Stages[1].StepIDs, ",") != "lint,publish,test" {
		t.Fatalf("stages = %+v", plan.Stages)
	}
	position := map[string]int{}
	for i, id := range plan.OrderedStepIDs {
		position[id] = i
	}
	if position["prepare"] > position["test"] || position["lint"] > position["test"] || position["package"] > position["publish"] {
		t.Fatalf("ordered steps violate dependencies: %v", plan.OrderedStepIDs)
	}
	if len(plan.Digest) != 64 {
		t.Fatalf("digest = %q", plan.Digest)
	}
	again, err := NewIntentCompiler().Compile(input)
	if err != nil || again.Digest != plan.Digest {
		t.Fatalf("digest is not deterministic: %v, err %v", again, err)
	}

	simple, err := compiler.Compile("goal release; step alpha; step beta depends_on alpha")
	if err != nil || simple.Goal != "release" || len(simple.OrderedStepIDs) != 2 {
		t.Fatalf("identifier goal plan = %+v, err %v", simple, err)
	}

	tokens, err = compiler.Tokenize("STEP a.b-1 -> { } ( ) , ;")
	if err != nil {
		t.Fatalf("tokenize punctuation: %v", err)
	}
	if tokens[1].Literal != "a.b-1" || tokens[len(tokens)-1].Kind != TokenEOF {
		t.Fatalf("tokens = %+v", tokens)
	}
}

func TestReleaseCoverageExtraIntentCompilerErrors(t *testing.T) {
	compiler := NewIntentCompiler()
	cases := []struct {
		name  string
		input string
		want  error
	}{
		{"blank", "   ", ErrMalformedIntentSyntax},
		{"unexpected character", "STEP a @", ErrMalformedIntentSyntax},
		{"unterminated string", `STEP a "open`, ErrMalformedIntentSyntax},
		{"newline in string", "STEP a \"open\nclose\"", ErrMalformedIntentSyntax},
		{"blank string", `STEP a ""`, ErrMalformedIntentSyntax},
		{"no steps", `GOAL "only goal"`, ErrMalformedIntentSyntax},
		{"unexpected statement", "hello", ErrMalformedIntentSyntax},
		{"goal without value", "GOAL ; STEP a", ErrMalformedIntentSyntax},
		{"goal arrow without statement", "GOAL g ->", ErrMalformedIntentSyntax},
		{"stage without id", "STAGE { STEP a }", ErrMalformedIntentSyntax},
		{"duplicate stage", "STAGE s { STEP a }; STAGE s { STEP b }", ErrDuplicateIntentNode},
		{"stage without brace", "STAGE s STEP a", ErrMalformedIntentSyntax},
		{"unclosed stage", "STAGE s { STEP a", ErrMalformedIntentSyntax},
		{"parallel without brace", "PARALLEL STEP a", ErrMalformedIntentSyntax},
		{"unclosed parallel", "PARALLEL { STEP a", ErrMalformedIntentSyntax},
		{"then without step", "STEP a THEN GOAL g", ErrMalformedIntentSyntax},
		{"step without id", "STEP \"label\"", ErrMalformedIntentSyntax},
		{"duplicate step", "STEP a; STEP a", ErrDuplicateIntentNode},
		{"dependency missing identifier", "STEP a DEPENDS_ON ;", ErrMalformedIntentSyntax},
		{"unclosed dependency list", "STEP a DEPENDS_ON (b", ErrMalformedIntentSyntax},
		{"trailing token", "STEP a b", ErrMalformedIntentSyntax},
		{"self dependency", "STEP a DEPENDS_ON a", ErrIntentCycleDetected},
		{"unknown dependency", "STEP a DEPENDS_ON missing", ErrUnknownDependency},
		{"cycle", "STEP a DEPENDS_ON b; STEP b DEPENDS_ON a", ErrIntentCycleDetected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := compiler.Compile(tc.input); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
	if compiler.CompileCount() != 0 {
		t.Fatalf("failed compilations were counted: %d", compiler.CompileCount())
	}

	if _, err := compiler.Parse(nil); !errors.Is(err, ErrMalformedIntentSyntax) {
		t.Fatalf("empty token stream error = %v", err)
	}
	if _, err := compiler.Synthesize(nil); !errors.Is(err, ErrMalformedIntentSyntax) {
		t.Fatalf("nil AST error = %v", err)
	}
	if _, err := compiler.Synthesize(&IntentASTNode{Kind: NodeKindRoot}); !errors.Is(err, ErrMalformedIntentSyntax) {
		t.Fatalf("AST without steps error = %v", err)
	}
	blankDep := &IntentASTNode{Kind: NodeKindRoot, Children: []*IntentASTNode{{ID: "a", Kind: NodeKindStep, DependsOn: []string{" "}}}}
	if _, err := compiler.Synthesize(blankDep); !errors.Is(err, ErrMalformedIntentSyntax) {
		t.Fatalf("blank dependency error = %v", err)
	}
	if got := mergeUniqueStrings([]string{"a", "a"}, []string{"a", "b"}); strings.Join(got, ",") != "a,b" {
		t.Fatalf("merged strings = %v", got)
	}
	steps := map[string]*IntentASTNode{}
	goal := ""
	collectASTNodes(nil, steps, &goal)
	if len(steps) != 0 {
		t.Fatal("nil node added steps")
	}
}
