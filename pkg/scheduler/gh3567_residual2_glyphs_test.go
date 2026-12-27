package scheduler

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/config"
)

// The expected string spells the glyph as an escape so the pin holds the
// legacy output bytes independently of the strutil constant that renders it.

func TestApplyDefaultToleranceForKind_GH3567ProgressIsByteIdentical(t *testing.T) {
	t.Parallel()
	var progress []string
	h := &RetentionToleranceHandler{onProgress: func(msg string) { progress = append(progress, msg) }}
	cfg := &config.RetentionToleranceConfig{Default: config.KindTolerance{MaxCount: 7}}
	effective := map[string]config.ParsedKindTolerance{}

	h.applyDefaultToleranceForKind(cfg, effective, "gh3567_kind", 3)

	require.Len(t, progress, 1)
	assert.Equal(t,
		"\u26a0\ufe0f Safe default retention tolerance automatically applied to unconfigured kind \"gh3567_kind\" (3 objects found). "+
			"Configure this kind explicitly in retention_tolerance.yaml to override.",
		progress[0])
	require.Contains(t, effective, "gh3567_kind")
	assert.Equal(t, 7, effective["gh3567_kind"].MaxCount)
}
