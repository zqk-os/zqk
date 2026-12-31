package state

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStateJournal_AcknowledgeBreakCLI_GH3783(t *testing.T) {
	projectRoot := setupStateIsolatedProject(t)
	storage.BuildPathAliasCacheForProject(projectRoot)

	kind := objects.KindChangeJournalEntry
	streamDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.MkdirAll(streamDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir), paths.DirPerm755))

	daily := filepath.Join(streamDir, "2025-12-01_stream.json")
	writeBrokenDailySegmentGH3783(t, daily, kind)

	// 1. Verify fails before acknowledgement.
	_, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify")
	require.Error(t, err)

	// 2. Mutual exclusion with --verify.
	_, err = executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify", "--acknowledge-break", "--reason", "test")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be used together")

	// 3. Missing --reason rejected.
	_, err = executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--acknowledge-break")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason is required")

	// 4. Valid --acknowledge-break --reason succeeds and records checkpoint + audit event.
	ackOut, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--acknowledge-break", "--reason", "upgrade from 0.15.5", "-f", "json")
	require.NoError(t, err, "acknowledge-break failed: %s", ackOut)
	var ackRes storage.StreamChainAcknowledgeResult
	require.NoError(t, json.Unmarshal([]byte(ackOut), &ackRes))
	assert.Equal(t, 1, ackRes.CheckpointsCreated)
	assert.True(t, ackRes.AuditEventRecorded)

	// 5. Verify now passes cleanly.
	verifyOut, err := executeStateCmd(t, NewStateCmd(), projectRoot, "journal", "--verify", "-f", "json")
	require.NoError(t, err, "state journal --verify after acknowledge-break: %s", verifyOut)
	var verifyRes storage.StreamChainVerificationResult
	require.NoError(t, json.Unmarshal([]byte(verifyOut), &verifyRes))
	assert.True(t, verifyRes.Valid, "verify must pass after audited checkpoint: %+v", verifyRes.Violations)
}

func writeBrokenDailySegmentGH3783(t *testing.T, path, kind string) {
	t.Helper()
	recs := []map[string]any{
		{"id": "CHA-3783-CLI-1", "kind": kind, "message": "one", "signer": "ACC-TEST", "prev_hash": storage.StreamChainGenesisHash},
		{"id": "CHA-3783-CLI-2", "kind": kind, "message": "two", "signer": "ACC-TEST", "prev_hash": strings.Repeat("d", 64)},
	}
	var payload []byte
	for _, rec := range recs {
		h, err := storage.ComputeStreamEntryHash(rec)
		require.NoError(t, err)
		rec["entry_hash"] = h
		line, err := json.Marshal(rec)
		require.NoError(t, err)
		payload = append(payload, line...)
		payload = append(payload, '\n')
	}
	require.NoError(t, fileutil.WriteFile(path, payload, paths.FilePerm600))
}
