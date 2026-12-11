package state

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStateJournal_ChainFieldsAndVerify_GH2780(t *testing.T) {
	projectRoot := setupStateIsolatedProject(t)
	storage.BuildPathAliasCacheForProject(projectRoot)
	require.NoError(t, fileutil.MkdirAll(projectRoot+"/"+paths.ProjectDataDir+"/"+paths.StreamsDir+"/"+objects.KindChangeJournalEntry, paths.DirPerm755))

	now := time.Now().UTC()
	var segPath string
	for i, id := range []string{"CHA-001", "CHA-002", "CHA-003"} {
		rec := map[string]any{
			"id":           id,
			"kind":         objects.KindChangeJournalEntry,
			"change_type":  "update",
			"object_ref":   "backlog_item:BLI-001",
			"diff_summary": "step " + id,
			"created_at":   now.Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			"created_by":   "ACC-TEST-ACTOR",
		}
		p, _, err := storage.AppendToStream(projectRoot, objects.KindChangeJournalEntry, id, rec, now)
		require.NoError(t, err)
		segPath = p
	}

	// 1. JSON output exposes entry_hash, prev_hash, and signer
	out, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "-f", "json")
	require.NoError(t, err, "state journal -f json failed: %s", out)

	var resp struct {
		Count     int               `json:"count"`
		Mutations []JournalMutation `json:"mutations"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &resp))
	require.GreaterOrEqual(t, resp.Count, 3)

	seen := make(map[string]JournalMutation)
	for _, m := range resp.Mutations {
		seen[m.ID] = m
	}
	for _, id := range []string{"CHA-001", "CHA-002", "CHA-003"} {
		m, ok := seen[id]
		require.True(t, ok, "expected journal entry %s in output", id)
		assert.NotEmpty(t, m.EntryHash, "expected entry_hash on %s", id)
		assert.NotEmpty(t, m.PrevHash, "expected prev_hash on %s", id)
		assert.Equal(t, "ACC-TEST-ACTOR", m.Signer, "expected signer on %s", id)
	}
	assert.Equal(t, seen["CHA-001"].EntryHash, seen["CHA-002"].PrevHash, "CHA-002 prev_hash should link to CHA-001 entry_hash")
	assert.Equal(t, seen["CHA-002"].EntryHash, seen["CHA-003"].PrevHash, "CHA-003 prev_hash should link to CHA-002 entry_hash")

	// 2. --verify passes on a clean chain
	verifyOut, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify", "-f", "json")
	require.NoError(t, err, "expected --verify to pass on clean chain, got: %s", verifyOut)
	var verifyRes storage.StreamChainVerificationResult
	require.NoError(t, json.Unmarshal([]byte(verifyOut), &verifyRes))
	assert.True(t, verifyRes.Valid)
	assert.GreaterOrEqual(t, verifyRes.EntriesVerified, 3)

	// Save original content for subsequent tamper tests
	origBytes, err := fileutil.ReadFile(segPath)
	require.NoError(t, err)
	origLines := strings.Split(strings.TrimSpace(string(origBytes)), "\n")
	require.Len(t, origLines, 3)

	// 3. Tampering (editing an entry) causes --verify to exit non-zero
	edited := strings.Replace(string(origBytes), "step CHA-002", "tampered CHA-002", 1)
	require.NoError(t, fileutil.WriteFile(segPath, []byte(edited), paths.FilePerm600))
	_, err = executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify")
	require.Error(t, err, "expected --verify to fail when an entry is edited")

	// 4. Removing an entry causes --verify to exit non-zero
	removed := origLines[0] + "\n" + origLines[2] + "\n"
	require.NoError(t, fileutil.WriteFile(segPath, []byte(removed), paths.FilePerm600))
	_, err = executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify")
	require.Error(t, err, "expected --verify to fail when an entry is removed")

	// 5. Reordering entries causes --verify to exit non-zero
	reordered := origLines[0] + "\n" + origLines[2] + "\n" + origLines[1] + "\n"
	require.NoError(t, fileutil.WriteFile(segPath, []byte(reordered), paths.FilePerm600))
	_, err = executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify")
	require.Error(t, err, "expected --verify to fail when entries are reordered")
}
