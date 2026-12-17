package workflow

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
)

func TestApplyStreamAdvisories_AbsentOmittedAndActiveRendered(t *testing.T) {
	t.Parallel()

	absentRoot := t.TempDir()
	outAbsent := whatsNextOut{Schema: whatsNextSchema}
	applyStreamAdvisories(&outAbsent, absentRoot)
	assert.Empty(t, outAbsent.StreamAdvisories)
	rawAbsent, err := json.Marshal(outAbsent)
	require.NoError(t, err)
	assert.NotContains(t, string(rawAbsent), `"stream_advisories"`)
	assert.NotContains(t, formatWhatsNextTable(outAbsent), "Stream Advisories:")

	root := t.TempDir()
	eventsPath := observerpkg.StreamObserverEventsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(eventsPath)))
	lines := `{"seq":1,"command":"zqk object promote BLI-15"}` + "\n" +
		`{"seq":2,"command":"zqk object promote BLI-15"}` + "\n"
	require.NoError(t, fileutil.WriteFile(eventsPath, []byte(lines), paths.FilePerm600))

	_, err = observerpkg.InterpretStream(context.Background(), root, observerpkg.StreamInterpreterOptions{})
	require.NoError(t, err)

	out := whatsNextOut{Schema: whatsNextSchema}
	applyStreamAdvisories(&out, root)
	require.Len(t, out.StreamAdvisories, 1)
	assert.Equal(t, observerpkg.PatternBarePromoteLoop, out.StreamAdvisories[0].PatternID)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"stream_advisories"`)
	assert.Contains(t, string(raw), `"pattern_id":"bare_promote_loop"`)

	table := formatWhatsNextTable(out)
	assert.Contains(t, table, "Stream Advisories:")
	assert.Contains(t, table, "[bare_promote_loop] (2x)")
}
