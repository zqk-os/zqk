package storage

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestVerifyStreamFileChain_GH2810(t *testing.T) {
	t.Parallel()

	buildTwoEntrySegment := func(t *testing.T) (string, streamChainTip, streamChainTip) {
		t.Helper()
		root := t.TempDir()
		segPath := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, "audit_event", "2026-12-12_pid1_stream.json")
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(segPath)))

		rec1 := map[string]any{"id": "AUD-1", "kind": "audit_event", "operation": "init"}
		tip1, err := attachStreamChainFields(segPath, rec1)
		require.NoError(t, err)
		line1, err := json.Marshal(rec1)
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(segPath, append(line1, '\n'), paths.FilePerm600))
		commitStreamChainTip(segPath, tip1)

		rec2 := map[string]any{"id": "AUD-2", "kind": "audit_event", "operation": "status"}
		tip2, err := attachStreamChainFields(segPath, rec2)
		require.NoError(t, err)
		line2, err := json.Marshal(rec2)
		require.NoError(t, err)
		combined := append(append(line1, '\n'), append(line2, '\n')...)
		require.NoError(t, fileutil.WriteFile(segPath, combined, paths.FilePerm600))
		return segPath, tip1, tip2
	}

	t.Run("lagging_tip_behind_unbroken_forward_extension_passes", func(t *testing.T) {
		t.Parallel()
		segPath, _, _ := buildTwoEntrySegment(t)
		// Tip is intentionally still at tip1 (simulating process exit between write and tip commit).
		entries, violations, err := VerifyStreamFileChain("audit_event", segPath)
		require.NoError(t, err)
		assert.Equal(t, 2, entries)
		assert.Empty(t, violations)
	})

	t.Run("truncated_segment_still_fails_closed", func(t *testing.T) {
		t.Parallel()
		segPath, _, tip2 := buildTwoEntrySegment(t)
		commitStreamChainTip(segPath, tip2)

		// Truncate segment back to only entry 1.
		data, err := fileutil.ReadFile(segPath)
		require.NoError(t, err)
		firstNL := 0
		for i, b := range data {
			if b == '\n' {
				firstNL = i + 1
				break
			}
		}
		require.NoError(t, fileutil.WriteFile(segPath, data[:firstNL], paths.FilePerm600))

		entries, violations, err := VerifyStreamFileChain("audit_event", segPath)
		require.NoError(t, err)
		assert.Equal(t, 1, entries)
		require.NotEmpty(t, violations)
		assert.Contains(t, violations[0].Reason, "entry count mismatch")
	})

	t.Run("spliced_history_before_lagging_tip_still_fails_closed", func(t *testing.T) {
		t.Parallel()
		segPath, _, _ := buildTwoEntrySegment(t)
		// Overwrite persisted tip at Count=1 with a different hash so history splice is caught.
		commitStreamChainTip(segPath, streamChainTip{
			Count:    1,
			LastHash: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef",
		})

		entries, violations, err := VerifyStreamFileChain("audit_event", segPath)
		require.NoError(t, err)
		assert.Equal(t, 2, entries)
		require.NotEmpty(t, violations)
		assert.Contains(t, violations[0].Reason, "chain tip hash mismatch")
	})
}
