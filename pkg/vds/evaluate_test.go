package vds

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvaluate_passStructuralAndObjectExists(t *testing.T) {
	lookup := func(_ context.Context, id string) (map[string]any, error) {
		if id == "GOAL-1" {
			return map[string]any{objects.FieldKeyID: "GOAL-1", objects.FieldKeyTitle: "Mission"}, nil
		}
		return nil, fileutil.ErrNotExist
	}
	chunks := []Chunk{{
		ChunkID:           "c1",
		Stage:             "intent_capture",
		Claim:             "Goal captures mission",
		WorkObjectRef:     "GOAL-1",
		RubricRef:         "POL-WORKFLOW-VDS#intent",
		DSLChecks:         []string{"object_exists:GOAL-1", "field_nonempty:GOAL-1:title"},
		EvidenceRefs:      []string{"GOAL-1"},
		GateIntent:        "yes",
		IndependentVerify: "pending",
	}}
	rep := Evaluate(context.Background(), chunks, &SpineProfile{ProfileID: "test"}, &Customization{}, EvalOptions{
		Lookup: lookup,
	})
	if rep.Verdict != "PASS" {
		t.Fatalf("verdict=%s brief=%s", rep.Verdict, rep.AgentBrief)
	}
	if len(rep.Chunks) != 1 || rep.Chunks[0].Verdict != "PASS" {
		t.Fatalf("chunk: %+v", rep.Chunks)
	}
}

func TestEvaluate_failMissingEvidence(t *testing.T) {
	chunks := []Chunk{{
		ChunkID:           "c2",
		Stage:             "implement",
		Claim:             "shipped feature",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      nil,
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	rep := Evaluate(context.Background(), chunks, nil, &Customization{
		TestExecution: TestExecutionPrefs{Mode: "scheduler"},
	}, EvalOptions{})
	if rep.Passed() {
		t.Fatal("expected fail without evidence_refs")
	}
}

func TestEvaluate_schedulerTestsNeedJobAndLog(t *testing.T) {
	chunks := []Chunk{{
		ChunkID:           "c3",
		Stage:             "implement",
		Claim:             "tests green",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      []string{"SCH-run-foo", filepath.Join(paths.ProjectDataDir, paths.LogsDir, paths.SchedulerSubdir, "test-bundles", "foo.log")},
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	rep := Evaluate(context.Background(), chunks, nil, &Customization{
		TestExecution: TestExecutionPrefs{Mode: "scheduler"},
	}, EvalOptions{})
	if !rep.Passed() {
		t.Fatalf("expected pass, got %s preds=%+v", rep.Verdict, rep.Chunks[0].Predicates)
	}
}

func TestEvaluate_foregroundTestsAcceptShellTestCommand(t *testing.T) {
	dir := t.TempDir()
	passScript := filepath.Join(dir, "pass_test.sh")
	failScript := filepath.Join(dir, "fail_test.sh")
	if err := fileutil.WriteFile(passScript, []byte("#!/bin/sh\nexit 0\n"), paths.FilePerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(failScript, []byte("#!/bin/sh\nexit 1\n"), paths.FilePerm755); err != nil {
		t.Fatal(err)
	}

	cust := &Customization{
		TestExecution: TestExecutionPrefs{Mode: "foreground"},
	}
	chunksPass := []Chunk{{
		ChunkID:           "shell-test",
		Stage:             "integrate_verify",
		Claim:             "payload gate passes",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      []string{"sh ./pass_test.sh"},
		GateIntegrate:     "yes",
		IndependentVerify: "yes",
	}}

	// Without RunCommands=true and without verified log/ci evidence, unexecuted test command must fail closed (never PASS or apply-verify).
	repUnverified := Evaluate(context.Background(), chunksPass, nil, cust, EvalOptions{ProjectRoot: dir, RunCommands: false})
	if repUnverified.Verdict != VerdictFail || repUnverified.Passed() {
		t.Fatalf("expected %s when RunCommands=false, got %s: %+v", VerdictFail, repUnverified.Verdict, repUnverified.Chunks[0].Predicates)
	}
	if len(repUnverified.PassedChunkIDs()) != 0 {
		t.Fatalf("expected PassedChunkIDs() empty when RunCommands=false, got %v", repUnverified.PassedChunkIDs())
	}
	if len(repUnverified.Chunks[0].Predicates) != 1 || !repUnverified.Chunks[0].Predicates[0].Skipped || repUnverified.Chunks[0].Predicates[0].OK {
		t.Fatalf("expected Skipped=true, OK=false when command not executed, got %+v", repUnverified.Chunks[0].Predicates)
	}

	// With RunCommands=true, passing command passes with unqualified PASS.
	repPass := Evaluate(context.Background(), chunksPass, nil, cust, EvalOptions{ProjectRoot: dir, RunCommands: true})
	if repPass.Verdict != VerdictPass || !repPass.Passed() {
		t.Fatalf("expected unqualified PASS when RunCommands=true and test exits 0, got %s preds=%+v", repPass.Verdict, repPass.Chunks[0].Predicates)
	}

	// With RunCommands=true and failing test script, evaluate must fail.
	chunksFail := []Chunk{{
		ChunkID:           "shell-test-fail",
		Stage:             "integrate_verify",
		Claim:             "payload gate fails",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      []string{"sh ./fail_test.sh"},
		GateIntegrate:     "yes",
		IndependentVerify: "yes",
	}}
	repFail := Evaluate(context.Background(), chunksFail, nil, cust, EvalOptions{ProjectRoot: dir, RunCommands: true})
	if repFail.Passed() {
		t.Fatalf("expected fail when RunCommands=true and test exits 1, got PASS")
	}
}

func TestEvaluate_schedulerTestsRejectMissingLogUnderProjectRoot(t *testing.T) {
	dir := t.TempDir()
	chunks := []Chunk{{
		ChunkID:           "sched-missing-log",
		Stage:             "implement",
		Claim:             "tests green",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      []string{"SCH-run-foo", filepath.Join(paths.ProjectDataDir, paths.LogsDir, "missing.log")},
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	cust := &Customization{TestExecution: TestExecutionPrefs{Mode: "scheduler"}}
	rep := Evaluate(context.Background(), chunks, nil, cust, EvalOptions{ProjectRoot: dir})
	if rep.Passed() {
		t.Fatalf("expected missing log file under ProjectRoot to fail, got PASS: %+v", rep.Chunks[0].Predicates)
	}
}

func TestEvaluate_standardChecksPassFailClosed(t *testing.T) {
	dir := t.TempDir()
	if r := EvalPredicate(context.Background(), "standard_checks_pass", Chunk{}, EvalOptions{ProjectRoot: dir}); r.OK {
		t.Fatalf("expected empty chunk standard_checks_pass to fail closed, got %+v", r)
	}
	if r := EvalPredicate(context.Background(), "standard_checks_pass", Chunk{EvidenceRefs: []string{"nonexistent/file.txt"}}, EvalOptions{ProjectRoot: dir}); r.OK {
		t.Fatalf("expected nonexistent evidence ref under ProjectRoot to fail closed, got %+v", r)
	}
	existing := filepath.Join(dir, "proof.log")
	if err := fileutil.WriteFile(existing, []byte("ok\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if r := EvalPredicate(context.Background(), "standard_checks_pass", Chunk{EvidenceRefs: []string{"proof.log"}}, EvalOptions{ProjectRoot: dir}); !r.OK {
		t.Fatalf("expected existing evidence ref to pass standard_checks_pass, got %+v", r)
	}
}

func TestLoadSpineFromRepo(t *testing.T) {
	root := findRepoRoot(t)
	spine, err := LoadSpine(root, DefaultSpineProfileRel)
	if err != nil {
		t.Fatal(err)
	}
	if spine.ProfileID == "" || len(spine.Stages) != 5 {
		t.Fatalf("spine: %+v", spine)
	}
}

func TestEvaluate_includesGlossaryFromPins(t *testing.T) {
	cust := &Customization{Glossary: GlossaryBinding{TermRef: "GLS-PIN"}}
	chunks := []Chunk{{
		ChunkID: "c", Stage: "design", Claim: "x", RubricRef: "r",
		DSLChecks:    []string{"smoke_or_integration_evidence_present"},
		EvidenceRefs: []string{"smoke-log"}, GateDesign: "yes", IndependentVerify: "yes",
	}}
	rep := Evaluate(context.Background(), chunks, nil, cust, EvalOptions{})
	if rep.GlossaryTermRef != "GLS-PIN" || rep.GlossaryResolvedBy != "customization" {
		t.Fatalf("%+v", rep)
	}
	if rep.GlossaryCanonicalTitle != GlossaryCanonicalTitle {
		t.Fatalf("title=%s", rep.GlossaryCanonicalTitle)
	}
}

func TestInitChunksFile(t *testing.T) {
	dir := t.TempDir()
	path, created, err := InitChunksFile(dir, false)
	if err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
	if _, err := fileutil.Stat(path); err != nil {
		t.Fatal(err)
	}
	_, created2, err := InitChunksFile(dir, false)
	if err != nil || created2 {
		t.Fatalf("second init should not create: created=%v err=%v", created2, err)
	}
}

func TestEvaluate_StandardChecksPassFailsClosedWhenRunCommandsFalse(t *testing.T) {
	chunks := []Chunk{{
		ChunkID:           "c-stub",
		Stage:             "implement",
		Claim:             "stubbed standard checks",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"standard_checks_pass"},
		EvidenceRefs:      []string{"go test ./..."},
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	rep := Evaluate(context.Background(), chunks, nil, nil, EvalOptions{RunCommands: false})
	if rep.Passed() || rep.Verdict != "FAIL" {
		t.Fatalf("expected standard_checks_pass with RunCommands=false to fail closed, got verdict=%s brief=%s", rep.Verdict, rep.AgentBrief)
	}
}

func TestEvaluate_CommandlessEvidenceOnlyDoesNotProduceUnqualifiedPass(t *testing.T) {
	chunks := []Chunk{{
		ChunkID:           "c-ev-only",
		Stage:             "implement",
		Claim:             "tests referenced in evidence",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"tests_ok_per_customization"},
		EvidenceRefs:      []string{"ci://build/1"},
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	rep := Evaluate(context.Background(), chunks, nil, &Customization{
		TestExecution: TestExecutionPrefs{Mode: "ci"},
	}, EvalOptions{RunCommands: false})
	if rep.Verdict == "PASS" {
		t.Fatalf("expected qualified verdict (not unqualified PASS) when run_commands=false, got verdict=%s", rep.Verdict)
	}
	if rep.Verdict != VerdictPassEvidenceOnly {
		t.Fatalf("expected %s, got %s", VerdictPassEvidenceOnly, rep.Verdict)
	}
	if !rep.Passed() {
		t.Fatalf("expected Passed()=true for %s, got false", rep.Verdict)
	}

	// Deferred command_exit_code must fail closed under Evaluate when RunCommands=false.
	cmdChunks := []Chunk{{
		ChunkID:           "c-cmd-defer",
		Stage:             "implement",
		Claim:             "command must run",
		RubricRef:         "CRIT-1",
		DSLChecks:         []string{"command_exit_code:false"},
		EvidenceRefs:      []string{"log.txt"},
		GateImplement:     "yes",
		IndependentVerify: "yes",
	}}
	cmdRep := Evaluate(context.Background(), cmdChunks, nil, nil, EvalOptions{RunCommands: false})
	if cmdRep.Passed() || cmdRep.Verdict != "FAIL" {
		t.Fatalf("expected deferred command_exit_code with RunCommands=false to FAIL in Evaluate, got verdict=%s", cmdRep.Verdict)
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := fileutil.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := wd
	for i := 0; i < 8; i++ {
		if _, err := fileutil.Stat(filepath.Join(dir, DefaultSpineProfileRel)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skip("repo spine profile not found from test cwd")
	return ""
}

func TestLoadRepoVDSChunks_LaunchGoModuleCanonicalCalibrated(t *testing.T) {
	root := findRepoRoot(t)
	chunks, err := LoadChunks(filepath.Join(root, DefaultChunksRel))
	if err != nil {
		t.Fatalf("LoadChunks(%s): %v", DefaultChunksRel, err)
	}
	var target *Chunk
	for i := range chunks {
		if chunks[i].ChunkID == "launch-go-module-canonical" {
			target = &chunks[i]
			break
		}
	}
	if target == nil {
		t.Fatalf("expected chunk launch-go-module-canonical in %s", DefaultChunksRel)
	}
	var foundTestCmd bool
	for _, ref := range target.EvidenceRefs {
		if isTestCommandEvidence(ref) {
			foundTestCmd = true
			if ref == "go test ./cmd/zqk/... -timeout 60s" {
				t.Fatalf("launch-go-module-canonical still uses unbounded 60s ./cmd/zqk/... fan-out: %q", ref)
			}
		}
	}
	if !foundTestCmd {
		t.Fatalf("launch-go-module-canonical missing runnable go test command in evidence_refs: %v", target.EvidenceRefs)
	}
}
