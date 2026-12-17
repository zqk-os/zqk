package whatsnext_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	observerpkg "github.com/zqk-os/zqk/pkg/observer"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestEvaluateStreamAdvisories_AbsentMalformedAndEmptyOmitted(t *testing.T) {
	t.Parallel()

	assert.Nil(t, whatsnext.EvaluateStreamAdvisories(""))

	absentRoot := t.TempDir()
	assert.Nil(t, whatsnext.EvaluateStreamAdvisories(absentRoot))

	rawOmitted, err := json.Marshal(whatsnext.WhatsNextOut{Schema: whatsnext.WhatsNextSchema})
	require.NoError(t, err)
	assert.NotContains(t, string(rawOmitted), `"stream_advisories"`)

	corruptRoot := t.TempDir()
	recPath := observerpkg.StreamRecommendationsPath(corruptRoot)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(recPath)))
	require.NoError(t, fileutil.WriteFile(recPath, []byte("{corrupt"), paths.FilePerm600))
	assert.Nil(t, whatsnext.EvaluateStreamAdvisories(corruptRoot))
}

func TestEvaluateStreamAdvisories_SurfacesActiveAndOmitsPolicyCovered(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	eventsPath := observerpkg.StreamObserverEventsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))
	lines := `{"seq":1,"command":"zqk object promote BLI-12"}` + "\n" +
		`{"seq":2,"command":"zqk object promote BLI-12"}` + "\n" +
		`{"seq":3,"command":"zqk test run TST-1","exit_code":124,"error":"timed out"}` + "\n" +
		`{"seq":4,"command":"zqk test run TST-1","exit_code":124,"error":"timed out"}` + "\n"
	require.NoError(t, fileutil.WriteFile(eventsPath, []byte(lines), paths.FilePerm600))

	_, err := observerpkg.InterpretStream(context.Background(), root, observerpkg.StreamInterpreterOptions{})
	require.NoError(t, err)

	// Promote one pattern to policy coverage so only the uncovered pattern remains active.
	_, err = observerpkg.PromotePatternToPolicy(root, observerpkg.PatternRepeatedTimeoutRetry, "POL-TIMEOUT-001", "covered")
	require.NoError(t, err)

	advisories := whatsnext.EvaluateStreamAdvisories(root)
	require.Len(t, advisories, 1)
	assert.Equal(t, observerpkg.PatternBarePromoteLoop, advisories[0].PatternID)
	assert.False(t, advisories[0].PolicyCovered)

	sp := &mockStorageProvider{}
	out, err := whatsnext.Execute(context.Background(), sp, root, &whatsnext.QueryRequest{
		SkipMeasure:       true,
		SkipPersonaFilter: true,
	})
	require.NoError(t, err)
	require.Len(t, out.StreamAdvisories, 1)
	assert.Equal(t, observerpkg.PatternBarePromoteLoop, out.StreamAdvisories[0].PatternID)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"stream_advisories"`)
	assert.NotContains(t, string(raw), observerpkg.PatternRepeatedTimeoutRetry)

	// Promote remaining pattern -> Execute omits stream_advisories cleanly.
	_, err = observerpkg.PromotePatternToPolicy(root, observerpkg.PatternBarePromoteLoop, "POL-PROMOTE-001", "covered")
	require.NoError(t, err)

	outAfter, err := whatsnext.Execute(context.Background(), sp, root, &whatsnext.QueryRequest{
		SkipMeasure:       true,
		SkipPersonaFilter: true,
	})
	require.NoError(t, err)
	assert.Empty(t, outAfter.StreamAdvisories)
	rawAfter, err := json.Marshal(outAfter)
	require.NoError(t, err)
	assert.NotContains(t, string(rawAfter), `"stream_advisories"`)
}
