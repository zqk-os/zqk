package storage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func buildGH3783SignedRecord(t *testing.T, id, kind, msg, prevHash string) (map[string]any, string) {
	t.Helper()
	rec := map[string]any{
		"id":        id,
		"kind":      kind,
		"message":   msg,
		"signer":    "ACC-TEST",
		"prev_hash": prevHash,
	}
	h, err := ComputeStreamEntryHash(rec)
	require.NoError(t, err)
	rec[StreamFieldEntryHash] = h
	return rec, h
}

func appendGH3783Records(t *testing.T, path string, recs []map[string]any) {
	t.Helper()
	var payload []byte
	for _, r := range recs {
		line, err := json.Marshal(r)
		require.NoError(t, err)
		payload = append(payload, line...)
		payload = append(payload, '\n')
	}
	require.NoError(t, fileutil.WriteFile(path, payload, paths.FilePerm600))
}

func setupGH3783StreamDir(t *testing.T, kind string) (string, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, ensureHermeticTestRootLayout(root))
	ensureProcessAndAuditDirs(t, root)
	sf, err := NewStorageFactory(context.Background(), root)
	require.NoError(t, err)
	t.Cleanup(func() {
		var fos *FileObjectStorage
		if s, ok := sf.GetStorage().(*FileObjectStorage); ok {
			fos = s
		}
		assert.NoError(t, RunProjectTestTeardown(TempProjectTeardown(root, fos)))
	})
	BuildPathAliasCacheForProject(root)
	streamDir := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, kind)
	require.NoError(t, fileutil.EnsureDir(streamDir))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProjectDataDir, paths.StateDir)))
	return root, streamDir
}

func TestAcknowledgeStreamChainBreaks_PreUpgradeBreakAndPostCheckpointStrict_GH3783(t *testing.T) {
	kind := objects.KindChangeJournalEntry
	root, streamDir := setupGH3783StreamDir(t, kind)

	daily := filepath.Join(streamDir, "2025-12-01"+streamFileSuffix)
	rec1, h1 := buildGH3783SignedRecord(t, "CHA-3783-1", kind, "first", StreamChainGenesisHash)
	// Simulate pre-upgrade compaction/dedup gap: prev_hash is neither genesis nor h1,
	// though rec2's own entry_hash is valid.
	rec2, h2 := buildGH3783SignedRecord(t, "CHA-3783-2", kind, "after-gap", strings.Repeat("a", 64))
	rec3, h3 := buildGH3783SignedRecord(t, "CHA-3783-3", kind, "chained", h2)
	appendGH3783Records(t, daily, []map[string]any{rec1, rec2, rec3})

	// Also seed a stale .tip sidecar as seen after pre-upgrade consolidation.
	commitStreamChainTip(daily, streamChainTip{Count: 4, LastHash: strings.Repeat("b", 64)})

	res, err := VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "pre-upgrade break must fail verify before acknowledgement")

	secCtx := pkgctx.NewSystemSecurityContext()
	ackRes, err := AcknowledgeStreamChainBreaks(context.Background(), secCtx, StreamChainAcknowledgeOptions{
		ProjectRoot: root,
		StreamKinds: []string{kind, objects.KindAuditEvent},
		Signer:      "ACC-OP-3783",
		Reason:      "pre-0.15.6 daily consolidation gap",
	})
	require.NoError(t, err)
	require.NotNil(t, ackRes)
	assert.Equal(t, 1, ackRes.CheckpointsCreated)
	assert.True(t, ackRes.AuditEventRecorded)
	assert.Equal(t, []string{daily}, ackRes.FilesAcknowledged)

	// Verify both the repaired stream (3 entries) and the newly recorded audit_event (1 entry).
	res, err = VerifyStreamChains(root, kind, objects.KindAuditEvent)
	require.NoError(t, err)
	assert.True(t, res.Valid, "verify must pass after audited checkpoint: %+v", res.Violations)
	assert.Equal(t, 4, res.EntriesVerified)

	// 1. Valid post-checkpoint append starting from h3 must pass.
	rec4, h4 := buildGH3783SignedRecord(t, "CHA-3783-4", kind, "post-cp-ok", h3)
	appendGH3783Records(t, daily, []map[string]any{rec1, rec2, rec3, rec4})
	commitStreamChainTip(daily, streamChainTip{Count: 4, LastHash: h4})

	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.True(t, res.Valid, "valid post-checkpoint append must verify: %+v", res.Violations)

	// 2. Subsequent un-audited prev_hash break AFTER checkpoint must fail closed!
	rec5Bad, h5Bad := buildGH3783SignedRecord(t, "CHA-3783-5", kind, "post-cp-bad", strings.Repeat("c", 64))
	appendGH3783Records(t, daily, []map[string]any{rec1, rec2, rec3, rec4, rec5Bad})
	commitStreamChainTip(daily, streamChainTip{Count: 5, LastHash: h5Bad})

	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "post-checkpoint prev_hash break must fail verify")
	require.NotEmpty(t, res.Violations)
	assert.Contains(t, res.Violations[0].Reason, "prev_hash mismatch")

	// Restore valid 4-entry file, then tamper with prefix entry 1 (keep valid entry_hash for rec1?
	// Even if someone recomputed rec1's entry_hash, prefix_sha256 catches it).
	rec1Tampered, _ := buildGH3783SignedRecord(t, "CHA-3783-1", kind, "rewritten-history", StreamChainGenesisHash)
	appendGH3783Records(t, daily, []map[string]any{rec1Tampered, rec2, rec3, rec4})
	commitStreamChainTip(daily, streamChainTip{Count: 4, LastHash: h4})

	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "tampering pre-checkpoint entry must fail prefix_sha256")
	var foundPrefixMismatch bool
	for _, v := range res.Violations {
		if strings.Contains(v.Reason, "checkpoint prefix_sha256 mismatch") {
			foundPrefixMismatch = true
		}
	}
	assert.True(t, foundPrefixMismatch, "expected prefix_sha256 mismatch, got %+v", res.Violations)

	// 3. Truncating below checkpoint.EntryCount must fail.
	appendGH3783Records(t, daily, []map[string]any{rec1, rec2})
	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "truncating below checkpoint must fail")

	// 4. Tampering with .checkpoint.json itself must fail.
	appendGH3783Records(t, daily, []map[string]any{rec1, rec2, rec3, rec4})
	cpPath, ok := paths.StreamChainCheckpointPathForSegment(daily)
	require.True(t, ok)
	cpRaw, err := fileutil.ReadFile(cpPath)
	require.NoError(t, err)
	cpTampered := strings.Replace(string(cpRaw), `"pre-0.15.6 daily consolidation gap"`, `"forged"`, 1)
	require.NoError(t, fileutil.WriteFile(cpPath, []byte(cpTampered), paths.FilePerm600))

	res, err = VerifyStreamChains(root, kind)
	require.NoError(t, err)
	assert.False(t, res.Valid, "tampered checkpoint file must fail verify")
	assert.Contains(t, res.Violations[0].Reason, "checkpoint_hash mismatch")
	_ = h1
}

func TestAcknowledgeStreamChainBreaks_NegativeBoundaries_GH3783(t *testing.T) {
	kind := objects.KindChangeJournalEntry
	root, streamDir := setupGH3783StreamDir(t, kind)

	// Empty reason rejected.
	_, err := AcknowledgeStreamChainBreaks(context.Background(), pkgctx.NewSystemSecurityContext(), StreamChainAcknowledgeOptions{
		ProjectRoot: root,
		StreamKinds: []string{kind},
		Reason:      "   ",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reason is required")

	// Empty signer + nil secCtx rejected.
	_, err = AcknowledgeStreamChainBreaks(context.Background(), nil, StreamChainAcknowledgeOptions{
		ProjectRoot: root,
		StreamKinds: []string{kind},
		Reason:      "valid reason",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "signer is required")

	// Tampered entry_hash must be refused without creating a checkpoint.
	daily := filepath.Join(streamDir, "2025-12-02"+streamFileSuffix)
	rec1, _ := buildGH3783SignedRecord(t, "CHA-TAMPER-1", kind, "original", StreamChainGenesisHash)
	rec1["message"] = "tampered-without-rehash"
	appendGH3783Records(t, daily, []map[string]any{rec1})

	ackRes, err := AcknowledgeStreamChainBreaks(context.Background(), pkgctx.NewSystemSecurityContext(), StreamChainAcknowledgeOptions{
		ProjectRoot: root,
		StreamKinds: []string{kind},
		Reason:      "attempt on tampered entry",
	})
	require.Error(t, err)
	require.NotNil(t, ackRes)
	assert.Equal(t, 0, ackRes.CheckpointsCreated)
	assert.NotEmpty(t, ackRes.RefusedFiles)

	cpPath, ok := paths.StreamChainCheckpointPathForSegment(daily)
	require.True(t, ok)
	_, statErr := fileutil.Stat(cpPath)
	assert.True(t, fileutil.IsNotExist(statErr), "checkpoint must not be written for tampered entry")
}
