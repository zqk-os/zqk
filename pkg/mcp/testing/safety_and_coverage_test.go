package testing

import (
	"bytes"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProcessorRegistry_SafetyAndDeterministicList(t *testing.T) {
	t.Parallel()

	var nilReg *ProcessorRegistry
	nilReg.Register("x", func() ResponseProcessor { return &IgnoreErrorsProcessor{} })
	if _, err := nilReg.Get("x"); err == nil {
		t.Fatalf("expected error on nil registry Get")
	}
	if nilReg.List() != nil {
		t.Fatalf("expected nil List on nil registry")
	}

	// Zero-value registry initializes lazily, ignores blank/nil factories, and sorts List().
	var reg ProcessorRegistry
	reg.Register("  ", func() ResponseProcessor { return &IgnoreErrorsProcessor{} })
	reg.Register("nil-factory", nil)
	reg.Register("zeta", func() ResponseProcessor { return &IgnoreErrorsProcessor{} })
	reg.Register("alpha", func() ResponseProcessor { return &ElicitationToSuccessProcessor{} })

	if got, want := reg.List(), []string{"alpha", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("List() = %v, want sorted %v", got, want)
	}
	if _, err := reg.Get("nil-factory"); err == nil {
		t.Fatalf("expected error for unregistered nil-factory")
	}
	if p, err := reg.Get("alpha"); err != nil || p == nil {
		t.Fatalf("expected alpha processor, got (%v, %v)", p, err)
	}
}

func TestScenarioWriter_SafetyGuardsAndAtomicWrite(t *testing.T) {
	t.Parallel()

	var nilWriter *ScenarioWriter
	sc := &TestScenario{Name: "atomic-test"}
	if err := nilWriter.Write(nil, &bytes.Buffer{}); err == nil {
		t.Fatalf("expected error for nil scenario")
	}
	if err := nilWriter.Write(sc, nil); err == nil {
		t.Fatalf("expected error for nil writer")
	}
	if err := nilWriter.WriteToFile(nil, "/tmp/x.yaml"); err == nil {
		t.Fatalf("expected error for nil scenario in WriteToFile")
	}
	if err := nilWriter.WriteToFile(sc, "   "); err == nil {
		t.Fatalf("expected error for blank filePath")
	}
	if _, err := nilWriter.WriteToBytes(nil); err == nil {
		t.Fatalf("expected error for nil scenario in WriteToBytes")
	}

	outPath := filepath.Join(t.TempDir(), "nested", "scenario.yaml")
	if err := NewScenarioWriter().WriteToFile(sc, outPath); err != nil {
		t.Fatalf("WriteToFile failed: %v", err)
	}
	if !fileutil.Exists(outPath) {
		t.Fatalf("expected file at %s", outPath)
	}
}

func TestResponseProcessors_NilGuards(t *testing.T) {
	t.Parallel()

	sampleErr := errors.New("boom")

	var nilFn ResponseProcessorFunc
	if res, err, cont := nilFn.ProcessResponse("ok", sampleErr); res != "ok" || err != sampleErr || !cont {
		t.Fatalf("nil ResponseProcessorFunc changed result: %v %v %v", res, err, cont)
	}

	var nilTranslator *ErrorTranslatorProcessor
	if _, err, cont := nilTranslator.ProcessResponse("ok", sampleErr); err != sampleErr || !cont {
		t.Fatalf("nil ErrorTranslatorProcessor failed")
	}
	if _, err, cont := (&ErrorTranslatorProcessor{}).ProcessResponse("ok", sampleErr); err != sampleErr || !cont {
		t.Fatalf("ErrorTranslatorProcessor with nil TranslateFunc failed")
	}

	var nilChain *ChainedResponseProcessor
	if _, err, cont := nilChain.ProcessResponse("ok", sampleErr); err != sampleErr || !cont {
		t.Fatalf("nil ChainedResponseProcessor failed")
	}
	chain := &ChainedResponseProcessor{Processors: []ResponseProcessor{nil, &IgnoreErrorsProcessor{}}}
	if _, err, cont := chain.ProcessResponse("ok", sampleErr); err != nil || !cont {
		t.Fatalf("ChainedResponseProcessor with nil element failed: %v %v", err, cont)
	}

	var nilCond *ConditionalProcessor
	if _, err, cont := nilCond.ProcessResponse("ok", sampleErr); err != sampleErr || !cont {
		t.Fatalf("nil ConditionalProcessor failed")
	}
	condNilTarget := &ConditionalProcessor{Condition: func(any, error) bool { return true }}
	if _, err, cont := condNilTarget.ProcessResponse("ok", sampleErr); err != sampleErr || !cont {
		t.Fatalf("ConditionalProcessor with nil Processor failed")
	}

	var nilCfg *ResponseProcessorConfig
	if nilCfg.GetProcessorForStep("step1") != nil {
		t.Fatalf("expected nil from nil ResponseProcessorConfig")
	}
}
