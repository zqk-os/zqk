package quality

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestSentinelPipeline_SafetyGuards(t *testing.T) {
	t.Parallel()

	// Typed nil *SentinelPayload must return an error instead of panicking.
	p := BuildSentinelPipeline(nil, &mockAnalyzer{})
	var nilPayload *SentinelPayload
	if _, err := p.Run(&pipeline.Context{}, nilPayload); err == nil {
		t.Fatal("expected error for typed nil *SentinelPayload, got nil")
	}

	// Nil analyzer must fail closed instead of panicking in describe_scene.
	nilAnalyzerPipe := BuildSentinelPipeline(nil, nil)
	if _, err := nilAnalyzerPipe.Run(&pipeline.Context{}, &SentinelPayload{
		Frames: [][]byte{[]byte("frame")},
	}); err == nil {
		t.Fatal("expected error for nil MultimodalAnalyzer, got nil")
	}

	// Leading-dash or null-byte VideoURL must be rejected before invoking ffmpeg.
	for _, badURL := range []string{"-f", " -protocol_whitelist ", "video\x00.mp4", "   "} {
		if _, err := p.Run(&pipeline.Context{}, &SentinelPayload{
			VideoURL: badURL,
		}); err == nil {
			t.Errorf("expected error for invalid VideoURL %q, got nil", badURL)
		}
	}
}
