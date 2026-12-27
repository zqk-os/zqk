package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/authcred"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/systemcheck/policy"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

var errGlyphWriterClosed = errors.New("glyph test writer closed")

// budgetWriter accepts the first okWrites writes and fails every later one.
type budgetWriter struct {
	okWrites int
	written  []string
}

func (w *budgetWriter) Write(p []byte) (int, error) {
	if len(w.written) >= w.okWrites {
		return 0, errGlyphWriterClosed
	}
	w.written = append(w.written, string(p))
	return len(p), nil
}

func withBudgetWriter(cmd *cobra.Command, okWrites int) *budgetWriter {
	w := &budgetWriter{okWrites: okWrites}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), w))
	return w
}

func runVetConfigWithBudget(t *testing.T, okWrites int) *budgetWriter {
	t.Helper()
	cmd := NewVetConfigCmd()
	w := withBudgetWriter(cmd, okWrites)
	require.ErrorIs(t, runVetConfig(cmd, nil), errGlyphWriterClosed)
	return w
}

func TestStatusGlyphsVetConfigWriteFailures(t *testing.T) {
	assert.Empty(t, runVetConfigWithBudget(t, 0).written)
	assert.Equal(t, []string{"Vetting Configuration State...\n"}, runVetConfigWithBudget(t, 1).written)
}

func TestStatusGlyphsVetConfigMissingSettingsWriteFailure(t *testing.T) {
	setupVetConfigTestEnv(t)
	assert.Len(t, runVetConfigWithBudget(t, 1).written, 1)
}

func TestStatusGlyphsVetConfigInvalidSettingsWriteFailure(t *testing.T) {
	root := setupVetConfigTestEnv(t)
	settingsPath := clicontext.BrandSettingsPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(settingsPath)))
	require.NoError(t, fileutil.WriteStandardFile(settingsPath, []byte("paths:\n  invalid_yaml: [unclosed")))
	assert.Len(t, runVetConfigWithBudget(t, 1).written, 1)
}

func TestStatusGlyphsGitDeletionInfo(t *testing.T) {
	root := initTempGitRepo(t)
	gone := filepath.Join(root, "gone.txt")
	require.NoError(t, fileutil.WriteStandardFile(gone, []byte("bye\n")))
	runGitForKeystoreTest(t, root, "add", "gone.txt")
	runGitForKeystoreTest(t, root, "commit", "-m", "add gone")
	runGitForKeystoreTest(t, root, "rm", "-q", "gone.txt")
	runGitForKeystoreTest(t, root, "commit", "-m", "remove gone")

	info := findGitDeletionInfo(root, gone)
	require.NotNil(t, info)
	assert.Equal(t, "Security Test", info.Author)
	assert.Equal(t, "remove gone", info.CommitMsg)
	assert.Len(t, info.CommitHash, 40)
	assert.Nil(t, findGitDeletionInfo(root, filepath.Join(root, "never-tracked.txt")))
}

func TestStatusGlyphsCacheAuditCleanOutput(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "cache-audit"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	result := &CacheAuditResult{TotalEntries: 3, AuditTime: time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)}
	require.NoError(t, outputCacheAuditResults(cmd, result, "table"))
	assert.Equal(t, "Cache Audit Results\n===================\n\n"+
		"Total cache entries: 3\nStale entries: 0\nAudit time: 2026-12-27T09:30:00Z\n\n"+
		"✓ No stale entries found - cache is in sync with filesystem\n", out.String())
}

type glyphStubTransport struct {
	federation.Transport
	resp *federation.HandshakeResponse
}

func (s glyphStubTransport) SendHandshake(context.Context, string, federation.HandshakeRequest) (*federation.HandshakeResponse, error) {
	return s.resp, nil
}

func runGlyphInitiate(t *testing.T, resp *federation.HandshakeResponse, sp storage.ObjectStorageProvider) (string, error) {
	t.Helper()
	federation.SetDefaultTransport(glyphStubTransport{resp: resp})
	t.Cleanup(func() { federation.SetDefaultTransport(nil) })
	cmd, out := newSystemWave2CmdOut(t, newSystemWave2TempRoot(t), "table", sp)
	err := runInitiate(cmd, []string{"tcp://peer.example:9000"})
	return out.String(), err
}

func TestStatusGlyphsFederateInitiateAccepted(t *testing.T) {
	resp := &federation.HandshakeResponse{Accepted: true, KernelID: "K-REMOTE", PublicKey: "pub",
		Capabilities: []federation.Capability{{Kind: "agent_skill", ID: "SKILL-1", Name: "one"}}}
	out, err := runGlyphInitiate(t, resp, &systemWave2FuncStorage{})
	require.NoError(t, err)
	assert.Equal(t, "✅ Federated session established with: tcp://peer.example:9000\nRemote ID: K-REMOTE\nCapabilities: 1 shared\n", out)
}

func TestStatusGlyphsFederateInitiatePersistFailure(t *testing.T) {
	errPersist := errors.New("persist rejected")
	sp := &systemWave2FuncStorage{
		createFn: func(context.Context, *storage.SecurityContext, map[string]any) error { return errPersist },
		updateFn: func(context.Context, *storage.SecurityContext, string, map[string]any) error { return errPersist },
	}
	out, err := runGlyphInitiate(t, &federation.HandshakeResponse{Accepted: true, KernelID: "K-REMOTE"}, sp)
	assert.Empty(t, out)
	require.ErrorIs(t, err, errPersist)
	assert.Contains(t, err.Error(), "failed to persist federated node")
}

func TestStatusGlyphsFederateInitiateDeclined(t *testing.T) {
	out, err := runGlyphInitiate(t, &federation.HandshakeResponse{Message: "policy says no"}, &systemWave2FuncStorage{})
	assert.Empty(t, out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "federation handshake declined: policy says no")
}

func TestStatusGlyphsSnapshotNoticeWriters(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	writeSnapshotNotice(nil, logger, "ignored %d\n", 1)

	failing := &budgetWriter{}
	writeSnapshotNotice(failing, logger, "dropped %d\n", 2)
	assert.Empty(t, failing.written)

	ok := &budgetWriter{okWrites: 1}
	writeSnapshotNotice(ok, logger, "kept %d\n", 3)
	assert.Equal(t, []string{"kept 3\n"}, ok.written)
}

func glyphSnapshotStorage() *systemWave2FuncStorage {
	objs := map[string]map[string]any{
		"G-1": {objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal, "parent_ref": "G-2", "missing_ref": "G-MISS"},
		"G-2": {objects.FieldKeyID: "G-2", objects.FieldKeyKind: objects.KindGoal},
	}
	return &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			if obj, ok := objs[id]; ok {
				return obj, nil
			}
			return nil, storage.ErrObjectNotFound
		},
	}
}

func TestStatusGlyphsSnapshotReferenceWarnings(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	errBegin := errors.New("begin refused")
	cases := map[bool]string{
		false: "⚠️  Warning: 2 referenced object(s) not included in partial snapshot: G-2, G-MISS (pass --include-refs to include reference closure)\n",
		true:  "Included 1 transitively referenced object(s) (total: 2)\n⚠️  Warning: 1 referenced object(s) not found in live storage: G-MISS\n",
	}
	for includeRefs, want := range cases {
		var out bytes.Buffer
		flags := &SnapshotScenarioFlags{ObjectIDs: []string{"G-1"}, IncludeRefs: includeRefs}
		err := executeSnapshotWorkflow(context.Background(), glyphSnapshotStorage(), &wave2SnapshotManagerStub{beginErr: errBegin}, flags, logger, &out)
		require.ErrorIs(t, err, errBegin)
		assert.Equal(t, want, out.String(), "includeRefs=%v", includeRefs)
	}
}

func TestStatusGlyphsSnapshotAdaptorsVerbose(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileSystem)
	objs := []map[string]any{{objects.FieldKeyID: "BLI-007"}}
	cfg := &storage.AdaptorConfig{IDPrefix: "T-", IDMapping: map[string]string{}}
	var out bytes.Buffer
	require.NoError(t, applyAdaptorsToObjects(context.Background(), objs, []string{"id-remap"}, cfg, logger, true, &out))
	assert.Equal(t, "T-007", objs[0][objects.FieldKeyID])
	assert.Equal(t, "Applying adaptors: [id-remap]\nApplied adaptors to 1 objects\nID mappings: 1\n", out.String())
}

func TestStatusGlyphsSnapshotSuccessOutput(t *testing.T) {
	ts := time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)
	var out bytes.Buffer
	outputSnapshotSuccess(map[string]any{objects.FieldKeyID: "SCN-1"}, "/tmp/snap", []map[string]any{{}, {}}, ts, "/tmp/snap/snapshot.csnap", &out)
	assert.Equal(t, "\n✅ Snapshot captured successfully!\n"+
		"  Scenario ID: SCN-1\n"+
		"  Target: /tmp/snap\n"+
		"  Objects: 2\n"+
		"  Timestamp: 2026-12-27T09:30:00Z\n"+
		"  Compressed: /tmp/snap/snapshot.csnap\n", out.String())

	writeSnapshotOut(nil, "ignored\n")
	failing := &budgetWriter{}
	writeSnapshotOut(failing, "dropped\n")
	assert.Empty(t, failing.written)
}

func newGlyphOutputCmd(out *bytes.Buffer) *cobra.Command {
	cmd := &cobra.Command{Use: "aggregate-audit"}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), out))
	return cmd
}

func TestStatusGlyphsAggregationResults(t *testing.T) {
	var out bytes.Buffer
	result := &storage.AuditAggregationResult{MetricID: "MET-1"}
	require.NoError(t, outputAggregationResults(newGlyphOutputCmd(&out), result))
	assert.Equal(t, "\n✅ Aggregation complete!\n"+
		"  - Events processed: 0\n  - Metrics created: 0\n  - Metric ID: MET-1\n  - Events updated: 0\n"+
		"\nℹ️  No events in window. Audit event counts only drop when you pass --delete (or --archive).\n"+
		"   Run from project root; use -v for debug (e.g. CAS fallback). If using graph storage, ensure audit events are in the graph.\n", out.String())

	out.Reset()
	require.NoError(t, outputNoCleanupMessage(newGlyphOutputCmd(&out)))
	assert.Equal(t, "\nℹ️  Events marked as aggregated but not archived/deleted.\n   Use --archive or --delete to clean up processed events.\n", out.String())
}

func TestStatusGlyphsAggregateCleanupWriteFailures(t *testing.T) {
	result := &storage.AuditAggregationResult{EventsProcessed: []string{"AUD-1"}}
	for _, handler := range []func(*AggregateAuditContext, *storage.AuditAggregationResult) error{handleDeleteCleanup, handleArchiveCleanup} {
		cmd := &cobra.Command{Use: "aggregate-audit"}
		withBudgetWriter(cmd, 0)
		require.ErrorIs(t, handler(&AggregateAuditContext{Cmd: cmd}, result), errGlyphWriterClosed)
	}
}

func TestStatusGlyphsAggregateCleanupDecisionErrors(t *testing.T) {
	decision, err := parseAggregateAuditCleanupDecisionFromFlags(&cobra.Command{Use: "bare"})
	require.Error(t, err)
	assert.Empty(t, decision.Mode)

	err = executeAggregateAuditCleanupCore(&AggregateAuditContext{}, nil, aggregateAuditCleanupDecision{Mode: "shred"})
	require.ErrorContains(t, err, "unknown cleanup mode: shred")
}

func TestStatusGlyphsAggregateCPUProfile(t *testing.T) {
	cmd := &cobra.Command{Use: "bare"}
	stop, err := setupCPUProfilingForAggregate(cmd)
	require.NoError(t, err)
	stop()

	cmd.Flags().String("cpu-profile", "", "")
	require.NoError(t, cmd.Flags().Set("cpu-profile", filepath.Join(t.TempDir(), "agg.pprof")))
	stop, err = setupCPUProfilingForAggregate(cmd)
	require.NoError(t, err)
	nestedStop, nestedErr := setupCPUProfilingForAggregate(cmd)
	stop()
	require.ErrorContains(t, nestedErr, "failed to start CPU profile")
	assert.Nil(t, nestedStop)

	require.NoError(t, cmd.Flags().Set("cpu-profile", filepath.Join(t.TempDir(), "missing", "agg.pprof")))
	stop, err = setupCPUProfilingForAggregate(cmd)
	require.ErrorContains(t, err, "failed to create CPU profile")
	assert.Nil(t, stop)
}

func TestStatusGlyphsIdentityStatus(t *testing.T) {
	root := t.TempDir()
	cmd := &cobra.Command{Use: "status"}
	sec := &pkgctx.SecurityContext{AccountID: "ACC-GLYPH", Roles: []string{"ROL-AGENT-SEAT"}}
	cmd.SetContext(pkgctx.WithSecurityContext(context.Background(), sec))

	mcpCtx := cli.ContextForProjectRoot(root)
	mcpCtx.Profile = systemProfileMCP
	ident := identityStatusForStatus(cmd, mcpCtx, root)
	require.NotNil(t, ident)
	assert.Equal(t, "ACC-GLYPH", ident[objects.FieldKeyAccountID])
	onDisk, written := authcred.ReadIdentityStatus(root)
	assert.False(t, written, "MCP sessions must not overwrite the ambient identity file")
	assert.Empty(t, onDisk.AccountID)

	require.NotNil(t, identityStatusForStatus(cmd, nil, root))
	bare := &cobra.Command{Use: "status"}
	bare.SetContext(context.Background())
	fromDisk := identityStatusForStatus(bare, nil, root)
	require.NotNil(t, fromDisk)
	assert.Equal(t, "ACC-GLYPH", fromDisk[objects.FieldKeyAccountID])
	assert.Nil(t, identityStatusForStatus(bare, nil, t.TempDir()))
}

func newGlyphStatusRoot(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	configPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(configPath)))
	require.NoError(t, fileutil.WriteStandardFile(configPath, []byte("project_name: glyph-status\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(root, paths.ProcessDir)))
	capPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "cap_review_result.json")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(capPath)))
	require.NoError(t, fileutil.WriteStandardFile(capPath, []byte(`{"system_check":true}`)))
	return root, capPath
}

func glyphCapReview(t *testing.T, root string) map[string]any {
	t.Helper()
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	ctx := cli.ContextForProjectRoot(root)
	ctx.Profile = systemProfileMCP
	data, err := buildStatusData(cmd, ctx, false)
	require.NoError(t, err)
	capReview, ok := data["cap_review"].(map[string]any)
	require.True(t, ok, "cap_review missing from %#v", data)
	return capReview
}

func TestStatusGlyphsCapReviewFreshness(t *testing.T) {
	root, capPath := newGlyphStatusRoot(t)
	fresh := glyphCapReview(t, root)
	assert.Equal(t, false, fresh["stale"])
	assert.Equal(t, true, fresh["system_check_effective"])

	old := time.Now().Add(-3 * time.Hour)
	require.NoError(t, fileutil.Chtimes(capPath, old, old))
	stale := glyphCapReview(t, root)
	assert.Equal(t, true, stale["stale"])
	assert.Equal(t, false, stale["system_check_effective"])
	assert.Contains(t, stale["stale_note"], "do not treat system_check as pristine")
}

func TestStatusGlyphsStateRestoreComplete(t *testing.T) {
	root := setupRestoreTest(t)
	snapshotPath := createTestRestoreCSnap(t, root, "glyph.csnap", []map[string]any{
		{"id": "GOAL-GLYPH-1", "kind": "goal", "title": "Glyph Goal"},
	})
	output, err := executeRestoreCmd(root, "--input", snapshotPath)
	require.NoError(t, err)
	assert.Contains(t, output, "\n✅ Restore complete. 1 objects written (1 created, 0 updated), 0 skipped.\n")
}

func TestStatusGlyphsStateRestoreDryRunMissingRefs(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "state-restore"}
	cmd.SetOut(&out)
	plan := &storage.SelectiveImportPlan{
		Policy:                storage.ConflictPolicyOverwrite,
		TotalInput:            1,
		Created:               []string{"GOAL-1"},
		MissingRefDiagnostics: []storage.MissingRefDiagnostic{{RefID: "GOAL-GONE", ReferencedBy: []string{"GOAL-1"}}},
	}
	require.NoError(t, renderStateRestoreDryRun(cmd, plan))
	assert.Equal(t, "[dry-run] Selective import preview (policy=overwrite, input=1 objects, no files modified)\n"+
		"  Created (1): GOAL-1\n  Updated (0)\n  Skipped (0)\n"+
		"  ⚠️  Missing external refs (1):\n    - GOAL-GONE (referenced by: GOAL-1)\n", out.String())
}

func TestStatusGlyphsCASDuplicateSummary(t *testing.T) {
	hits := make([]caspkg.CASDuplicateIDHit, 9)
	for i := range hits {
		hits[i] = caspkg.CASDuplicateIDHit{Kind: "goal", ObjectID: fmt.Sprintf("GOAL-%d", i), Paths: []string{"a", "b"}}
	}
	var buf strings.Builder
	writeCASDuplicateIDSummary(&buf, caspkg.CASDuplicateIDInventory{DuplicateCount: 9, Hits: hits})
	lines := strings.Split(buf.String(), "\n")
	require.Len(t, lines, 14)
	assert.Equal(t, "❌ 9 object id(s) have multiple hash-named CAS blobs (object-id cache keeps one path — filesystem scan is authoritative).", lines[1])
	assert.Equal(t, "      - GOAL-7 (goal): 2 blobs", lines[10])
	assert.Equal(t, "      … and 1 more", lines[11])

	buf.Reset()
	writeCASDuplicateIDSummary(&buf, caspkg.CASDuplicateIDInventory{})
	assert.Empty(t, buf.String())
	assert.Equal(t, "(none)", basenameList(nil))
}

func glyphPolicyResults() []*policy.Result {
	return []*policy.Result{
		{GateName: "secrets", Passed: true, Message: "clean", Warnings: []string{"slow scan"}},
		{GateName: "doc-links", Message: "2 broken", Violations: []string{"README.md#x"}},
	}
}

func TestStatusGlyphsCheckPolicyOutput(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "check-policy"}
	cmd.SetOut(&out)
	require.NoError(t, writeCheckPolicyOutput(cmd, glyphPolicyResults(), false, true))
	assert.Equal(t, "✅ PASS: secrets - clean\n   ⚠ slow scan\n❌ FAIL: doc-links - 2 broken\n   • README.md#x\n", out.String())
}

func TestStatusGlyphsCheckPolicyWriteFailures(t *testing.T) {
	results := glyphPolicyResults()
	cases := []struct {
		results  []*policy.Result
		okWrites int
	}{
		{results[:1], 0}, {results[:1], 1}, {results[1:], 0}, {results[1:], 1},
	}
	for _, tc := range cases {
		cmd := &cobra.Command{Use: "check-policy"}
		cmd.SetOut(&budgetWriter{okWrites: tc.okWrites})
		require.ErrorIs(t, writeCheckPolicyOutput(cmd, tc.results, false, true), errGlyphWriterClosed)
	}
}

func TestStatusGlyphsMigrationResult(t *testing.T) {
	result := &migration.ExecutionResult{
		Status:         "partial",
		StepsCompleted: 1,
		StepsTotal:     3,
		Duration:       1500 * time.Millisecond,
		Errors:         []error{errors.New("step two failed")},
		StepResults: []migration.StepResult{
			{StepID: "copy", Success: true, Metadata: map[string]any{"count": 4, "created": 3, objects.FieldKeySkipped: 1, "errors": 0}},
			{StepID: "rewrite", Error: errors.New("bad field"), Metadata: map[string]any{"errors": 2}},
			{StepID: "noop"},
		},
	}
	want := "\nMigration completed: partial\n" +
		"Steps: 1/3 completed\n" +
		"Duration: 1.5s\n" +
		"\nStep Results:\n" +
		"  ✓ copy (count: 4) (created: 3) (skipped: 1)\n" +
		"  ✗ rewrite (errors: 2)\n" +
		"    Error: bad field\n" +
		"  ✗ noop\n" +
		"\nErrors: 1\n" +
		"  - step two failed\n"
	assert.Equal(t, want, formatMigrationExecutionResult(result))
}

func TestStatusGlyphsVetConfigOutput(t *testing.T) {
	root := setupVetConfigTestEnv(t)
	cmd := NewVetConfigCmd()
	w := withBudgetWriter(cmd, 10)
	require.Error(t, runVetConfig(cmd, nil))
	require.Len(t, w.written, 2)
	assert.Equal(t, "✗ Missing critical brand settings file: "+clicontext.BrandSettingsPath(root)+"\n", w.written[1])
}
