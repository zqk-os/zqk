package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/consensus"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func runMeshSubcommandForTest(t *testing.T, args []string, stdin string) (string, error) {
	t.Helper()
	cmd := NewMeshCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	if stdin != "" {
		cmd.SetIn(strings.NewReader(stdin))
	}
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func writeTestSnapshotFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	err := fileutil.WriteStandardFile(path, []byte(content))
	require.NoError(t, err)
	return path
}

func mustRunQuorumJSON(t *testing.T, args []string, stdin string) QuorumReport {
	t.Helper()
	jsonOut, err := runMeshSubcommandForTest(t, args, stdin)
	require.NoError(t, err)
	var report QuorumReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	return report
}

type meshErrorCase struct {
	name    string
	args    []string
	wantErr string
}

func assertMeshErrorCases(t *testing.T, cases []meshErrorCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runMeshSubcommandForTest(t, tc.args, "")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestMeshQuorum_HealthyCausalChain_OutputParity(t *testing.T) {
	snapshot := `{
  "partitions": [
    {"cluster_id": "cluster-a", "partition_id": "part-1", "state_hash": "sha256:aaa", "epoch": 1, "clock": {"node-1": 1, "node-2": 0}},
    {"cluster_id": "cluster-b", "partition_id": "part-2", "state_hash": "sha256:bbb", "epoch": 2, "clock": {"node-1": 1, "node-2": 2}}
  ]
}`
	inputPath := writeTestSnapshotFile(t, "healthy.json", snapshot)

	tableOut, err := runMeshSubcommandForTest(t, []string{"quorum", "--input", inputPath, "--format", "table"}, "")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Quorum Status: healthy (partitions=2, forks=0)")
	assert.Contains(t, tableOut, "cluster-a")
	assert.Contains(t, tableOut, "cluster-b")

	jsonOut, err := runMeshSubcommandForTest(t, []string{"quorum", "--input", inputPath, "--format", "json"}, "")
	require.NoError(t, err)
	var jsonReport QuorumReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonReport))
	assert.Equal(t, quorumStatusHealthy, jsonReport.Status)
	assert.Equal(t, 2, jsonReport.PartitionCount)
	assert.Equal(t, 0, jsonReport.ForkCount)
	assert.Empty(t, jsonReport.Forks)

	yamlOut, err := runMeshSubcommandForTest(t, []string{"quorum", "--input", inputPath, "--format", "yaml"}, "")
	require.NoError(t, err)
	var yamlReport QuorumReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.Equal(t, jsonReport.Status, yamlReport.Status)
	assert.Equal(t, jsonReport.PartitionCount, yamlReport.PartitionCount)
	assert.Equal(t, jsonReport.ForkCount, yamlReport.ForkCount)
}

func TestMeshQuorum_ConcurrentForkDetection(t *testing.T) {
	yamlSnapshot := `partitions:
  - cluster_id: cluster-east
    partition_id: p1
    state_hash: sha256:east-111
    epoch: 4
    clock:
      east-1: 3
      west-1: 1
  - cluster_id: cluster-west
    partition_id: p2
    state_hash: sha256:west-222
    epoch: 4
    clock:
      east-1: 1
      west-1: 3
`
	inputPath := writeTestSnapshotFile(t, "fork.yaml", yamlSnapshot)

	report := mustRunQuorumJSON(t, []string{"quorum", "-i", inputPath, "-f", "json"}, "")
	assert.Equal(t, quorumStatusForkDetected, report.Status)
	assert.Equal(t, 2, report.PartitionCount)
	assert.Equal(t, 1, report.ForkCount)
	require.Len(t, report.Forks, 1)
	assert.Equal(t, "concurrent", report.Forks[0].Relation)
	assert.False(t, report.Forks[0].Equivocation)

	tableOut, err := runMeshSubcommandForTest(t, []string{"quorum", "-i", inputPath}, "")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "Quorum Status: fork_detected")
	assert.Contains(t, tableOut, "Detected Forks:")
	assert.Contains(t, tableOut, "concurrent")
}

func TestMeshQuorum_SameClockEquivocationAndStdin(t *testing.T) {
	bareArray := `[
  {"cluster_id": "cluster-a", "partition_id": "p1", "state_hash": "sha256:hash-alpha", "epoch": 5, "clock": {"n1": 2, "n2": 2}},
  {"cluster_id": "cluster-b", "partition_id": "p2", "state_hash": "sha256:hash-beta", "epoch": 5, "clock": {"n1": 2, "n2": 2}}
]`
	report := mustRunQuorumJSON(t, []string{"quorum", "--input", "-", "--format", "json"}, bareArray)
	assert.Equal(t, quorumStatusEquivocation, report.Status)
	assert.Equal(t, 1, report.ForkCount)
	require.Len(t, report.Forks, 1)
	assert.Equal(t, "equal", report.Forks[0].Relation)
	assert.True(t, report.Forks[0].Equivocation)
}

func TestMeshQuorum_NegativeAndCorruptInputBoundaries(t *testing.T) {
	missingFile := filepath.Join(t.TempDir(), "does-not-exist.json")
	emptyFile := writeTestSnapshotFile(t, "empty.json", "   \n")
	emptyList := writeTestSnapshotFile(t, "empty_list.json", `{"partitions": []}`)
	badJSON := writeTestSnapshotFile(t, "bad.json", `{"partitions": [}`)
	badYAML := writeTestSnapshotFile(t, "bad.yaml", "partitions:\n  - [unclosed")
	missingClock := writeTestSnapshotFile(t, "no_clock.json", `{"partitions": [{"cluster_id":"c1","partition_id":"p1","state_hash":"h1","epoch":1}]}`)
	emptyClockNode := writeTestSnapshotFile(t, "bad_clock.json", `{"partitions": [{"cluster_id":"c1","partition_id":"p1","state_hash":"h1","epoch":1,"clock":{"   ": 1}}]}`)
	negativeEpoch := writeTestSnapshotFile(t, "neg_epoch.json", `{"partitions": [{"cluster_id":"c1","partition_id":"p1","state_hash":"h1","epoch":-1,"clock":{"n1": 1}}]}`)
	validFile := writeTestSnapshotFile(t, "valid.json", `{"partitions": [{"cluster_id":"c1","partition_id":"p1","state_hash":"h1","epoch":1,"clock":{"n1": 1}}]}`)

	cases := []meshErrorCase{
		{name: "missing input flag", args: []string{"quorum"}, wantErr: "--input is required"},
		{name: "unreadable file", args: []string{"quorum", "--input", missingFile}, wantErr: "reading input file"},
		{name: "empty file", args: []string{"quorum", "--input", emptyFile}, wantErr: "empty"},
		{name: "empty partitions", args: []string{"quorum", "--input", emptyList}, wantErr: "at least one partition"},
		{name: "malformed json", args: []string{"quorum", "--input", badJSON}, wantErr: "parse JSON"},
		{name: "malformed yaml", args: []string{"quorum", "--input", badYAML}, wantErr: "parse YAML"},
		{name: "missing vector clock", args: []string{"quorum", "--input", missingClock}, wantErr: "vector clock is required"},
		{name: "empty clock node id", args: []string{"quorum", "--input", emptyClockNode}, wantErr: "invalid vector clock"},
		{name: "negative epoch", args: []string{"quorum", "--input", negativeEpoch}, wantErr: "greater than or equal to 0"},
		{name: "unsupported format", args: []string{"quorum", "--input", validFile, "--format", "xml"}, wantErr: "unsupported --format"},
	}

	assertMeshErrorCases(t, cases)
}

func TestMeshReconcile_MajorityQuorumWin_OutputParity(t *testing.T) {
	proposals := `{
  "proposals": [
    {"cluster_id": "cluster-a", "state_hash": "sha256:majority", "epoch": 4, "clock": {"n1": 3, "n2": 2}, "voters": ["v1", "v2", "v3"]},
    {"cluster_id": "cluster-b", "state_hash": "sha256:minority", "epoch": 6, "clock": {"n1": 1, "n3": 5}, "voters": ["v4", "v5"]}
  ]
}`
	inputPath := writeTestSnapshotFile(t, "proposals.json", proposals)

	tableOut, err := runMeshSubcommandForTest(t, []string{"reconcile", "--input", inputPath, "--total-nodes", "5", "--format", "table"}, "")
	require.NoError(t, err)
	assert.Contains(t, tableOut, "sha256:majority")
	assert.Contains(t, tableOut, "3 / 5 (quorum=3)")
	assert.Contains(t, tableOut, "{n1:3, n2:2, n3:5}")

	jsonOut, err := runMeshSubcommandForTest(t, []string{"reconcile", "-i", inputPath, "-n", "5", "-f", "json"}, "")
	require.NoError(t, err)
	var jsonReport ReconcileReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &jsonReport))
	assert.Equal(t, "sha256:majority", jsonReport.WinnerStateHash)
	assert.Equal(t, int64(4), jsonReport.WinnerEpoch)
	assert.Equal(t, 3, jsonReport.Votes)
	assert.Equal(t, 3, jsonReport.QuorumRequired)
	assert.Equal(t, map[string]uint64{"n1": 3, "n2": 2, "n3": 5}, jsonReport.HealedClock)
	assert.False(t, jsonReport.DryRun)
	assert.False(t, jsonReport.Applied)

	yamlOut, err := runMeshSubcommandForTest(t, []string{"reconcile", "-i", inputPath, "-n", "5", "-f", "yaml"}, "")
	require.NoError(t, err)
	var yamlReport ReconcileReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.Equal(t, jsonReport.WinnerStateHash, yamlReport.WinnerStateHash)
	assert.Equal(t, jsonReport.HealedClock, yamlReport.HealedClock)
}

func TestMeshReconcile_DeterministicTieBreaking(t *testing.T) {
	yamlProposals := `proposals:
  - cluster_id: cluster-a
    state_hash: sha256:older-epoch
    epoch: 3
    clock:
      n1: 2
    voters: ["v1", "v2"]
  - cluster_id: cluster-b
    state_hash: sha256:newer-epoch
    epoch: 7
    clock:
      n2: 4
    voters: ["v3", "v4"]
`
	jsonOut, err := runMeshSubcommandForTest(t, []string{"reconcile", "--input", "-", "--total-nodes", "2", "--format", "json"}, yamlProposals)
	require.NoError(t, err)

	var report ReconcileReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, "sha256:newer-epoch", report.WinnerStateHash)
	assert.Equal(t, int64(7), report.WinnerEpoch)
	assert.Equal(t, "epoch", report.TieBreak)
	assert.Equal(t, 1, report.DiscardedCount)
}

func TestMeshReconcile_DryRunAndAtomicApplyStateFile(t *testing.T) {
	proposals := `[
  {"cluster_id": "cluster-a", "state_hash": "sha256:healed", "epoch": 8, "clock": {"n1": 5, "n2": 3}, "voters": ["v1", "v2"]}
]`
	inputPath := writeTestSnapshotFile(t, "apply_props.json", proposals)
	initialContent := "{\"state_hash\":\"sha256:initial\",\"clock\":{\"n1\":1}}\n"
	stateFile := writeTestSnapshotFile(t, "cluster_state.json", initialContent)

	dryOut, err := runMeshSubcommandForTest(t, []string{
		"reconcile", "--input", inputPath, "--total-nodes", "3", "--dry-run", "--apply-state-file", stateFile, "--format", "json",
	}, "")
	require.NoError(t, err)
	var dryReport ReconcileReport
	require.NoError(t, json.Unmarshal([]byte(dryOut), &dryReport))
	assert.True(t, dryReport.DryRun)
	assert.False(t, dryReport.Applied)

	afterDry, err := fileutil.ReadFile(stateFile)
	require.NoError(t, err)
	assert.Equal(t, initialContent, string(afterDry))

	applyOut, err := runMeshSubcommandForTest(t, []string{
		"reconcile", "--input", inputPath, "--total-nodes", "3", "--apply-state-file", stateFile, "--format", "json",
	}, "")
	require.NoError(t, err)
	var applyReport ReconcileReport
	require.NoError(t, json.Unmarshal([]byte(applyOut), &applyReport))
	assert.False(t, applyReport.DryRun)
	assert.True(t, applyReport.Applied)
	assert.Equal(t, stateFile, applyReport.ApplyStateFile)

	committedRaw, err := fileutil.ReadFile(stateFile)
	require.NoError(t, err)
	var persisted persistedMeshState
	require.NoError(t, json.Unmarshal(committedRaw, &persisted))
	assert.Equal(t, "sha256:healed", persisted.StateHash)
	assert.Equal(t, map[string]uint64{"n1": 5, "n2": 3}, persisted.Clock)
}

func TestMeshReconcile_SimulatedApplyFailureByteForByteRollback(t *testing.T) {
	originalBytes := []byte("{\"state_hash\":\"sha256:pre-heal\",\"clock\":{\"n1\":1,\"n2\":1}}\n")
	stateFile := writeTestSnapshotFile(t, "rollback_state.json", string(originalBytes))

	vc, err := consensus.NewVectorClockFromMap(map[string]uint64{"n1": 4, "n2": 2})
	require.NoError(t, err)
	proposals := []*consensus.ForkProposal{
		{
			ClusterID: "cluster-a",
			StateHash: "sha256:winner",
			Epoch:     9,
			Clock:     vc,
			Voters:    []string{"v1", "v2"},
		},
	}

	faultyStore := &fileBackedStateStore{
		path: stateFile,
		writeFunc: func(path string, _ []byte) error {
			if err := fileutil.WriteDurableSecureFile(path, []byte("CORRUPTED-PARTIAL-WRITE")); err != nil {
				return err
			}
			return errors.New("simulated disk flush failure")
		},
	}

	opts := reconcileOptions{totalNodes: 3, applyStateFile: stateFile, format: meshFormatJSON}
	_, err = executeReconcile(context.Background(), opts, proposals, faultyStore)
	require.Error(t, err)
	assert.True(t, errors.Is(err, consensus.ErrRollbackRequired))

	restoredBytes, err := fileutil.ReadFile(stateFile)
	require.NoError(t, err)
	assert.Equal(t, originalBytes, restoredBytes)

	// Also verify rollback deletes a file that did not exist before reconciliation.
	newFile := filepath.Join(t.TempDir(), "nonexistent_before.json")
	faultyNewStore := &fileBackedStateStore{
		path: newFile,
		writeFunc: func(path string, _ []byte) error {
			if err := fileutil.WriteDurableSecureFile(path, []byte("TEMP-PARTIAL")); err != nil {
				return err
			}
			return errors.New("simulated new-file write error")
		},
	}
	opts.applyStateFile = newFile
	_, err = executeReconcile(context.Background(), opts, proposals, faultyNewStore)
	require.Error(t, err)
	assert.True(t, errors.Is(err, consensus.ErrRollbackRequired))
	assert.False(t, fileutil.Exists(newFile))
}

func TestMeshReconcile_AdversarialRejectionZeroMutation(t *testing.T) {
	originalBytes := "{\"state_hash\":\"sha256:safe\",\"clock\":{\"n1\":1}}\n"
	stateFile := writeTestSnapshotFile(t, "protected_state.json", originalBytes)

	subQuorum := writeTestSnapshotFile(t, "sub_quorum.json", `{
  "proposals": [
    {"cluster_id": "c1", "state_hash": "h1", "epoch": 1, "clock": {"n1": 1}, "voters": ["v1", "v2"]},
    {"cluster_id": "c2", "state_hash": "h2", "epoch": 2, "clock": {"n2": 2}, "voters": ["v3", "v4"]}
  ]
}`)
	equivocation := writeTestSnapshotFile(t, "equiv.json", `{
  "proposals": [
    {"cluster_id": "c1", "state_hash": "h1", "epoch": 1, "clock": {"n1": 1}, "voters": ["v1", "v2"]},
    {"cluster_id": "c2", "state_hash": "h2", "epoch": 2, "clock": {"n2": 2}, "voters": ["v1", "v3"]}
  ]
}`)
	emptyProps := writeTestSnapshotFile(t, "empty_props.json", `{"proposals": []}`)
	missingClock := writeTestSnapshotFile(t, "no_clock_prop.json", `{"proposals": [{"cluster_id":"c1","state_hash":"h1","epoch":1,"voters":["v1"]}]}`)

	cases := []meshErrorCase{
		{name: "total nodes zero", args: []string{"reconcile", "--input", subQuorum, "--total-nodes", "0"}, wantErr: "--total-nodes must be >= 1"},
		{name: "total nodes negative", args: []string{"reconcile", "--input", subQuorum, "--total-nodes", "-3"}, wantErr: "--total-nodes must be >= 1"},
		{name: "sub-quorum shortfall", args: []string{"reconcile", "--input", subQuorum, "--total-nodes", "5", "--apply-state-file", stateFile}, wantErr: consensus.ErrQuorumShortfall.Error()},
		{name: "voter equivocation", args: []string{"reconcile", "--input", equivocation, "--total-nodes", "3", "--apply-state-file", stateFile}, wantErr: consensus.ErrVoterEquivocation.Error()},
		{name: "empty proposals", args: []string{"reconcile", "--input", emptyProps, "--total-nodes", "3"}, wantErr: "at least one fork proposal"},
		{name: "missing clock", args: []string{"reconcile", "--input", missingClock, "--total-nodes", "3"}, wantErr: "vector clock is required"},
		{name: "unsupported format", args: []string{"reconcile", "--input", subQuorum, "--total-nodes", "3", "--format", "csv"}, wantErr: "unsupported --format"},
	}

	assertMeshErrorCases(t, cases)

	afterBytes, err := fileutil.ReadFile(stateFile)
	require.NoError(t, err)
	assert.Equal(t, originalBytes, string(afterBytes))
}

func TestMeshQuorumReconcile_ASTAudit(t *testing.T) {
	auditor := qa.NewASTAuditor()
	targetFiles := []string{"quorum.go", "reconcile.go", "quorum_reconcile_test.go"}

	for _, file := range targetFiles {
		violations, err := auditor.AuditFile(file)
		require.NoError(t, err, "audit %s", file)
		for _, v := range violations {
			if v.Severity == "high" || v.Severity == "medium" || v.Severity == "error" {
				t.Errorf("AST violation [%s] in %s at %s: %s", v.Severity, file, v.Pos, v.Message)
			}
		}
	}
}

func TestRenderQuorumAndReconcileTables_PinLayout(t *testing.T) {
	t.Parallel()
	quorum, err := renderQuorumTable(QuorumReport{
		Status:         quorumStatusForkDetected,
		PartitionCount: 2,
		ForkCount:      1,
		Partitions: []QuorumPartitionView{
			{ClusterID: "c1", PartitionID: "p1", Epoch: 3, StateHash: "sha256:aa", Clock: map[string]uint64{"n1": 2}},
			{ClusterID: "cluster-b", PartitionID: "p2", Epoch: 12, StateHash: "sha256:bb"},
		},
		Forks: []QuorumForkView{
			{LeftClusterID: "c1", LeftPartitionID: "p1", RightClusterID: "cluster-b", RightPartitionID: "p2", Relation: "concurrent", Reason: ""},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "Quorum Status: fork_detected (partitions=2, forks=1)\n"+
		"\nPartitions:\n"+
		"CLUSTER    PARTITION  EPOCH  STATE HASH  CLOCK\n"+
		"c1         p1         3      sha256:aa   {n1:2}\n"+
		"cluster-b  p2         12     sha256:bb   {}\n"+
		"\nDetected Forks:\n"+
		"LEFT   RIGHT         RELATION    EQUIVOCATION  REASON\n"+
		"c1/p1  cluster-b/p2  concurrent  false         \n", quorum)

	reconcile, err := renderReconcileTable(ReconcileReport{
		WinnerClusterID: "c1",
		WinnerStateHash: "sha256:aa",
		WinnerEpoch:     3,
		Votes:           2,
		TotalNodes:      3,
		QuorumRequired:  2,
		TieBreak:        "quorum",
		WinningVoters:   []string{"v1", "v2"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Winner Cluster:       c1\n"+
		"Winner State Hash:    sha256:aa\n"+
		"Winner Epoch:         3\n"+
		"Votes:                2 / 3 (quorum=2)\n"+
		"Tie-Break:            quorum\n"+
		"Healed Clock:         {}\n"+
		"Winning Voters:       v1, v2\n"+
		"Discarded Proposals:  0\n"+
		"Dry Run:              false\n"+
		"Applied:              false\n", reconcile)
}
