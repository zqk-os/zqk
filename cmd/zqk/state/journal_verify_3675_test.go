package state

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStateJournal_VerifyAfterDailyConsolidation_GH3675(t *testing.T) {
	projectRoot := setupStateIsolatedProject(t)
	storage.BuildPathAliasCacheForProject(projectRoot)

	kind := objects.KindChangeJournalEntry
	streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.MkdirAll(streamDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir), paths.DirPerm755))

	date := "2020-01-01"
	segA := filepath.Join(streamDir, date+"_pid11_stream.json")
	segB := filepath.Join(streamDir, date+"_pid22_stream.json")
	writeStateGH3675Segment(t, segA, kind, []string{"CHA-3675-A1", "CHA-3675-A2"})
	writeStateGH3675Segment(t, segB, kind, []string{"CHA-3675-B1"})
	registerStateGH3675IDs(t, projectRoot, kind, map[string]string{
		"CHA-3675-A1": segA,
		"CHA-3675-A2": segA,
		"CHA-3675-B1": segB,
	})

	require.NoError(t, storage.CompactStreamRegistryForKind(projectRoot, kind))

	out, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify", "-f", "json")
	require.NoError(t, err, "state journal --verify after consolidation: %s", out)
	var res storage.StreamChainVerificationResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.True(t, res.Valid, "verify must pass after daily consolidation: %+v", res.Violations)
	assert.GreaterOrEqual(t, res.EntriesVerified, 3)
}

func writeStateGH3675Segment(t *testing.T, path, kind string, ids []string) {
	t.Helper()
	prev := storage.StreamChainGenesisHash
	var payload []byte
	for _, id := range ids {
		rec := map[string]any{
			"id":        id,
			"kind":      kind,
			"message":   id,
			"signer":    "ACC-TEST",
			"prev_hash": prev,
		}
		hash, err := storage.ComputeStreamEntryHash(rec)
		require.NoError(t, err)
		rec["entry_hash"] = hash
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		payload = append(payload, line...)
		payload = append(payload, '\n')
		prev = hash
	}
	require.NoError(t, fileutil.WriteFile(path, payload, paths.FilePerm600))
}

func registerStateGH3675IDs(t *testing.T, root, kind string, locs map[string]string) {
	t.Helper()
	byShard := make(map[string][]byte)
	for id, loc := range locs {
		shardPath := storage.GetRegistryPathForID(root, kind, id)
		line := fmt.Sprintf(`{"id":"%s","loc":"%s::0"}`+"\n", id, loc)
		byShard[shardPath] = append(byShard[shardPath], []byte(line)...)
	}
	for shardPath, payload := range byShard {
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(shardPath), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(shardPath, payload, paths.FilePerm600))
	}
}
