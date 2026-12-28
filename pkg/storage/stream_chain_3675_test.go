package storage

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMergeDailySegments_RechainsHashChain_GH3675(t *testing.T) {
	root := t.TempDir()
	BuildPathAliasCacheForProject(root)

	kind := objects.KindChangeJournalEntry
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.EnsureDir(streamDir))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, paths.StateDir)))

	date := "2020-01-01"
	segA := filepath.Join(streamDir, date+"_pid101_stream.json")
	segB := filepath.Join(streamDir, date+"_pid202_stream.json")
	segC := filepath.Join(streamDir, date+"_pid303_stream.json")

	writeGH3675ChainedSegment(t, segA, []map[string]any{
		{"id": "CHA-A1", "kind": kind, "message": "a1"},
		{"id": "CHA-A2", "kind": kind, "message": "a2"},
	})
	writeGH3675ChainedSegment(t, segB, []map[string]any{
		{"id": "CHA-B1", "kind": kind, "message": "b1"},
	})
	writeGH3675ChainedSegment(t, segC, []map[string]any{
		{"id": "CHA-C1", "kind": kind, "message": "c1"},
		{"id": "CHA-C2", "kind": kind, "message": "c2"},
	})

	registerGH3675LiveIDs(t, root, kind, map[string]string{
		"CHA-A1": segA,
		"CHA-A2": segA,
		"CHA-B1": segB,
		"CHA-C1": segC,
		"CHA-C2": segC,
	})

	for _, seg := range []string{segA, segB, segC} {
		entries, violations, err := VerifyStreamFileChain(kind, seg)
		require.NoError(t, err)
		assert.Empty(t, violations, "per-process segment %s should verify: %+v", seg, violations)
		assert.Greater(t, entries, 0)
	}

	require.NoError(t, CompactStreamRegistryForKind(root, kind))

	unified := filepath.Join(streamDir, date+streamFileSuffix)
	require.FileExists(t, unified)
	for _, seg := range []string{segA, segB, segC} {
		_, err := fileutil.Stat(seg)
		require.True(t, fileutil.IsNotExist(err), "pid segment %s should be merged away", seg)
	}

	res, err := VerifyStreamChains(root, kind)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.Valid, "consolidated daily stream must verify: %+v", res.Violations)
	assert.Equal(t, 5, res.EntriesVerified)
}

func TestVerifyStreamChains_LegacyConsolidatedGenesisBoundary_GH3675(t *testing.T) {
	root := t.TempDir()
	kind := objects.KindAuditEvent
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.EnsureDir(streamDir))

	daily := filepath.Join(streamDir, "2020-01-02"+streamFileSuffix)
	writeGH3675LegacyConcatenatedDaily(t, daily, kind)

	res, err := VerifyStreamChains(root, kind)
	require.NoError(t, err)
	require.NotNil(t, res)
	assert.True(t, res.Valid, "legacy consolidated daily file must verify under the documented genesis-boundary rule: %+v", res.Violations)
	assert.Equal(t, 3, res.EntriesVerified)

	raw, err := fileutil.ReadFile(daily)
	require.NoError(t, err)
	tampered := strings.Replace(string(raw), `"message":"legacy-b"`, `"message":"tampered"`, 1)
	require.NoError(t, fileutil.WriteFile(daily, []byte(tampered), paths.FilePerm600))
	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "tampered consolidated daily file must still fail verify")
}

func TestVerifyStreamFileChain_PIDShardRejectsGenesisBoundary_GH3675(t *testing.T) {
	root := t.TempDir()
	kind := objects.KindAuditEvent
	seg := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind, "2020-01-02_pid9_stream.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(seg)))
	writeGH3675LegacyConcatenatedDaily(t, seg, kind)

	_, violations, err := VerifyStreamFileChain(kind, seg)
	require.NoError(t, err)
	require.NotEmpty(t, violations, "PID shards must keep a strict genesis-only-at-start chain")
	assert.Contains(t, violations[0].Reason, "prev_hash mismatch")
}

func writeGH3675LegacyConcatenatedDaily(t *testing.T, path, kind string) {
	t.Helper()
	segA := path + ".srcA"
	segB := path + ".srcB"
	writeGH3675ChainedSegment(t, segA, []map[string]any{
		{"id": "AUD-LA1", "kind": kind, "message": "legacy-a"},
	})
	writeGH3675ChainedSegment(t, segB, []map[string]any{
		{"id": "AUD-LB1", "kind": kind, "message": "legacy-b"},
		{"id": "AUD-LB2", "kind": kind, "message": "legacy-c"},
	})
	a, err := fileutil.ReadFile(segA)
	require.NoError(t, err)
	b, err := fileutil.ReadFile(segB)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(path, append(a, b...), paths.FilePerm600))
}

func writeGH3675ChainedSegment(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	prev := StreamChainGenesisHash
	var payload []byte
	for _, rec := range records {
		rec[StreamFieldSigner] = "ACC-TEST"
		rec[StreamFieldPrevHash] = prev
		hash, err := ComputeStreamEntryHash(rec)
		require.NoError(t, err)
		rec[StreamFieldEntryHash] = hash
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		payload = append(payload, line...)
		payload = append(payload, '\n')
		prev = hash
	}
	require.NoError(t, fileutil.WriteFile(path, payload, paths.FilePerm600))
}

func registerGH3675LiveIDs(t *testing.T, root, kind string, locs map[string]string) {
	t.Helper()
	byShard := make(map[string][]byte)
	for id, loc := range locs {
		shardPath := GetRegistryPathForID(root, kind, id)
		line := fmt.Sprintf(`{"%s":"%s","loc":"%s::0"}`+"\n", objects.FieldKeyID, id, loc)
		byShard[shardPath] = append(byShard[shardPath], []byte(line)...)
	}
	for shardPath, payload := range byShard {
		require.NoError(t, fileutil.EnsureDir(filepath.Dir(shardPath)))
		require.NoError(t, fileutil.WriteFile(shardPath, payload, paths.FilePerm600))
	}
}
