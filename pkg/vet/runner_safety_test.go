package vet

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunner_NilGuardsAndDeterministicPrintReport(t *testing.T) {
	var nilRunner *Runner
	if _, err := nilRunner.Run(RunOptions{}); err == nil {
		t.Fatalf("expected error from nil Runner.Run")
	}

	r := &Runner{Root: t.TempDir()}
	// Nil writer / nil report must not panic.
	r.PrintReport(nil, &Report{})
	r.PrintReport(&bytes.Buffer{}, nil)

	report := &Report{
		Passed: true,
		SuiteResults: map[string]SuiteResult{
			"tree_police": {Suite: "tree_police", Passed: true},
			"docs":        {Suite: "docs", Passed: true},
			"hygiene":     {Suite: "hygiene", Passed: true},
			"payload":     {Suite: "payload", Passed: true},
		},
	}

	var first bytes.Buffer
	r.PrintReport(&first, report)
	for i := 0; i < 10; i++ {
		var buf bytes.Buffer
		r.PrintReport(&buf, report)
		if buf.String() != first.String() {
			t.Fatalf("PrintReport output is non-deterministic:\nfirst:\n%s\nnext:\n%s", first.String(), buf.String())
		}
	}
	out := first.String()
	idxDocs := strings.Index(out, "Suite docs")
	idxHygiene := strings.Index(out, "Suite hygiene")
	idxPayload := strings.Index(out, "Suite payload")
	idxTree := strings.Index(out, "Suite tree_police")
	if !(idxDocs < idxHygiene && idxHygiene < idxPayload && idxPayload < idxTree) {
		t.Fatalf("expected suites sorted alphabetically (docs < hygiene < payload < tree_police), got:\n%s", out)
	}
}
