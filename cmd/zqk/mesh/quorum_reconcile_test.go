package mesh

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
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

	jsonOut, err := runMeshSubcommandForTest(t, []string{"quorum", "-i", inputPath, "-f", "json"}, "")
	require.NoError(t, err)

	var report QuorumReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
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
	jsonOut, err := runMeshSubcommandForTest(t, []string{"quorum", "--input", "-", "--format", "json"}, bareArray)
	require.NoError(t, err)

	var report QuorumReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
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

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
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

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runMeshSubcommandForTest(t, tc.args, "")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}
