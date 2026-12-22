package tui

import (
	"bytes"
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	tuiMaxLinesPerFile = 1500
	forbiddenCmdPrefix = "github.com/zqk-os/zqk/cmd/"
	forbiddenCmdExact  = "github.com/zqk-os/zqk/cmd"
)

func TestTUI_StaticFloor_LineBudgetAndDecoupledImports(t *testing.T) {
	fset := token.NewFileSet()
	checkedFiles := 0
	checkedNonTestFiles := 0

	walkErr := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		checkedFiles++

		src, readErr := fileutil.ReadFile(path)
		require.NoError(t, readErr, "failed to read %s", path)

		lineCount := bytes.Count(src, []byte{'\n'})
		if len(src) > 0 && src[len(src)-1] != '\n' {
			lineCount++
		}
		assert.Less(t, lineCount, tuiMaxLinesPerFile,
			"file %s has %d lines, exceeding %d-line budget (F-ARCH-001)",
			filepath.ToSlash(path), lineCount, tuiMaxLinesPerFile)

		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		checkedNonTestFiles++

		parsed, parseErr := parser.ParseFile(fset, path, src, parser.ImportsOnly)
		require.NoError(t, parseErr, "failed to parse imports of %s", path)

		for _, imp := range parsed.Imports {
			impPath, unquoteErr := strconv.Unquote(imp.Path.Value)
			require.NoError(t, unquoteErr, "invalid import literal in %s", path)
			assert.False(t,
				impPath == forbiddenCmdExact || strings.HasPrefix(impPath, forbiddenCmdPrefix),
				"file %s must not import cmd package %q", filepath.ToSlash(path), impPath)
		}
		return nil
	})
	require.NoError(t, walkErr, "failed to walk pkg/tui directory")
	require.Greater(t, checkedFiles, 0, "expected at least one .go file in pkg/tui")
	require.Greater(t, checkedNonTestFiles, 0, "expected at least one non-test .go file in pkg/tui")
}

func TestTUI_NegativeBoundary_NilPortsAndEmptyRootSafe(t *testing.T) {
	restoreFDProbe := SetFDUsageProbeForTest(func() (int, int, error) {
		return -1, -1, errors.New("probe unavailable")
	})
	defer restoreFDProbe()

	cases := []struct {
		name  string
		build func(t *testing.T) *UIModel
	}{
		{
			name: "empty root and default empty ports",
			build: func(_ *testing.T) *UIModel {
				return NewUIModel("", "")
			},
		},
		{
			name: "temp dir root and explicit zero DataPorts",
			build: func(t *testing.T) *UIModel {
				return NewUIModelWithPorts(t.TempDir(), "state", DataPorts{})
			},
		},
	}

	ctx := context.Background()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.build(t)
			defer m.Close()

			m.Width = 100
			m.Height = 30

			assert.NotPanics(t, func() {
				m.RefreshPM(ctx, nil, nil)
				m.RefreshMetrics(ctx, nil, nil)
				m.RefreshScheduler(ctx, nil, nil)
				m.RefreshQA(ctx, nil, nil)
				m.RefreshHealth()
				m.RefreshInbox()
			})

			for tab := 0; tab < TotalTabs; tab++ {
				m.ActiveTab = tab
				assert.NotPanics(t, func() {
					m.RefreshActiveTab(ctx, nil, nil)
				})

				for _, idx := range []int{-1, 0, 99} {
					m.SelectedIndex = idx
					m.DetailModal = nil
					assert.NotPanics(t, func() {
						m.OpenSelectedItemDetail()
					})
					assert.Nil(t, m.DetailModal, "empty model tab %d idx %d must not open detail modal", tab, idx)
				}

				m.SelectedIndex = 0
				var rendered string
				assert.NotPanics(t, func() {
					rendered = Render(m)
				})
				assert.NotEmpty(t, rendered, "Render must return output for tab %d", tab)
			}

			assert.False(t, m.AcknowledgeInboxItem(""))
			assert.False(t, m.RespondInboxItem("", ""))
			assert.False(t, m.TriggerScheduledJob("", 0))
		})
	}
}
