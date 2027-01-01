package operational

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRun_SkipsInternalCountWhenBinaryUnavailable(t *testing.T) {
	tmp := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmp, ".zqk", "process"), 0o755))

	for _, bin := range []string{"", "/nonexistent/zqk-admin-3824"} {
		report, err := Run(context.Background(), nil, nil, RunOptions{
			ProjectRoot:                tmp,
			IncludeInternal:            true,
			ZQKBin:                     bin,
			ObjectCountByKindFromCache: map[string]int{"goal": 0},
		})
		require.NoError(t, err)
		require.NotNil(t, report)
		assert.Equal(t, 0, report.TotalInternal)
		assert.NotEmpty(t, report.InternalCountSkippedReason)
	}
}
