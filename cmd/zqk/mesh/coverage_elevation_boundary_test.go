package mesh

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/consensus"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingReader struct {
	err error
}

func (f failingReader) Read(_ []byte) (int, error) {
	return 0, f.err
}

type failingYAMLMarshaler struct {
	err error
}

func (f failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, f.err
}

func TestMesh_MissingSpecGuidanceAndHelperBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	assert.False(t, meshKindSpecInstalled("", objects.KindCapacityAdvertisement))
	assert.False(t, meshKindSpecInstalled(t.TempDir(), ""))

	// Isolated project WITHOUT .zqk/specs exercises missing-spec hints in advertise, lease, and market.
	proj := testkit.PrepareIsolatedTempProject(t, nil)
	t.Chdir(proj.Root)

	createStub := &cycle95MeshStubStorage{
		ObjectStorageProvider: proj.FileStorage,
		createErr:             errors.New("schema missing"),
	}
	_, err := executeMeshCmdWithStorage(t, proj, NewAdvertiseCmd(), []string{"compute", "--amount", "2"}, createStub)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec is not installed")

	_, err = executeMeshCmdWithStorage(t, proj, NewLeaseCmd(), []string{"res-1", "--from", "KER-REMOTE-1"}, createStub)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec is not installed")

	emptyStub := &cycle95MeshStubStorage{
		ObjectStorageProvider: proj.FileStorage,
		listResult:            &storage.QueryResult{Objects: nil},
	}
	out, err := executeMeshCmdWithStorage(t, proj, NewMarketCmd(), nil, emptyStub)
	require.NoError(t, err)
	assert.Contains(t, out, "Mesh marketplace unavailable")
}

func TestMeshQuorum_FlagInputMarshalAndClockBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Missing --input flag on bare cobra command.
	bareNoInput := &cobra.Command{Use: "quorum"}
	err := runQuorum(bareNoInput, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --input flag")

	// Has --input but missing --format flag.
	bareNoFormat := &cobra.Command{Use: "quorum"}
	bareNoFormat.Flags().String(flagMeshInput, "", "")
	err = runQuorum(bareNoFormat, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --format flag")

	// Stdin read error when input is '-'.
	stdinCmd := NewQuorumCmd()
	stdinCmd.SetIn(failingReader{err: errors.New("broken pipe")})
	_, err = readMeshInputBytes(stdinCmd, meshInputStdin)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading stdin")

	// Empty unmarshal input and malformed JSON array.
	var dummy map[string]any
	require.Error(t, unmarshalMeshInput([]byte("   "), &dummy))
	_, err = parsePartitionStates([]byte("[{bad json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse JSON input")

	// rawPartitionToState preserves ObservedAt UTC timestamp.
	obs := time.Date(2026, 6, 15, 10, 30, 0, 0, time.FixedZone("EDT", -4*3600))
	st, err := rawPartitionToState(quorumPartitionInput{
		ClusterID:   "c1",
		PartitionID: "p1",
		StateHash:   "sha256:abc",
		Epoch:       2,
		Clock:       map[string]uint64{"n1": 1},
		ObservedAt:  &obs,
	})
	require.NoError(t, err)
	assert.Equal(t, obs.UTC(), st.ObservedAt)

	// writeMeshStructured marshal failures for JSON and YAML.
	var outBuf bytes.Buffer
	outCmd := &cobra.Command{Use: "quorum"}
	outCmd.SetOut(&outBuf)
	handled, err := writeMeshStructured(outCmd, meshFormatJSON, make(chan int))
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal JSON output")

	handled, err = writeMeshStructured(outCmd, meshFormatYAML, failingYAMLMarshaler{err: errors.New("yaml fail")})
	assert.True(t, handled)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal YAML output")

	// Empty vector clock summary returns "{}".
	assert.Equal(t, "{}", formatVectorClockSummary(nil))
	assert.Equal(t, "{}", formatVectorClockSummary(map[string]uint64{}))
}

func TestFileBackedStateStore_BoundaryGuards(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	vc, err := consensus.NewVectorClockFromMap(map[string]uint64{"n1": 1})
	require.NoError(t, err)

	// Nil receiver / empty path guards across Snapshot, Apply, Restore.
	var nilStore *fileBackedStateStore
	_, err = nilStore.Snapshot()
	require.Error(t, err)
	require.Error(t, nilStore.Apply("sha256:abc", nil, vc))
	require.Error(t, nilStore.Restore([]byte("{}")))

	// Snapshot on directory path triggers non-IsNotExist read error.
	dirStore := newFileBackedStateStore(t.TempDir())
	_, err = dirStore.Snapshot()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read checkpoint state file")

	// Apply validation guards: empty state hash, nil/invalid vector clock, and nil writeFunc fallback.
	targetPath := filepath.Join(t.TempDir(), "state.json")
	store := &fileBackedStateStore{path: targetPath}
	require.ErrorIs(t, store.Apply("   ", nil, vc), consensus.ErrEmptyHash)
	require.Error(t, store.Apply("sha256:abc", nil, nil))
	require.NoError(t, store.Apply("sha256:abc", []byte("ok"), vc))
	assert.True(t, fileutil.Exists(targetPath))

	// Restore validation guards: empty checkpoint, corrupt JSON, and !Existed when file is already absent.
	require.Error(t, store.Restore(nil))
	require.Error(t, store.Restore([]byte("{not-json")))

	absentStore := newFileBackedStateStore(filepath.Join(t.TempDir(), "never-created.json"))
	cp, err := absentStore.Snapshot()
	require.NoError(t, err)
	require.NoError(t, absentStore.Restore(cp))
}

func TestMeshReconcile_FlagParsingAndExecutionBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Incrementally add flags to cover all 5 flag-read error branches in parseReconcileOptions.
	cmd := &cobra.Command{Use: "reconcile"}
	_, err := parseReconcileOptions(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --input flag")

	cmd.Flags().String(flagMeshInput, "", "")
	_, err = parseReconcileOptions(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --total-nodes flag")

	cmd.Flags().Int(flagMeshTotalNodes, 3, "")
	_, err = parseReconcileOptions(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --dry-run flag")

	cmd.Flags().Bool(flagMeshDryRun, false, "")
	_, err = parseReconcileOptions(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --apply-state-file flag")

	cmd.Flags().String(flagMeshApplyStateFile, "", "")
	_, err = parseReconcileOptions(cmd)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading --format flag")

	// runReconcile readMeshInputBytes error (missing --input value).
	_, err = runMeshSubcommandForTest(t, []string{"reconcile", "--total-nodes", "3"}, "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--input is required")

	// executeReconcile invalid totalNodes (NewSplitBrainReconciler error) and dry-run ArbitrateFork error.
	_, err = executeReconcile(context.Background(), reconcileOptions{totalNodes: 0}, nil, nil)
	require.Error(t, err)

	vc, err := consensus.NewVectorClockFromMap(map[string]uint64{"n1": 1})
	require.NoError(t, err)
	subQuorumProps := []*consensus.ForkProposal{
		{ClusterID: "c1", StateHash: "h1", Epoch: 1, Clock: vc, Voters: []string{"v1"}},
	}
	_, err = executeReconcile(context.Background(), reconcileOptions{totalNodes: 5, dryRun: true}, subQuorumProps, nil)
	require.ErrorIs(t, err, consensus.ErrQuorumShortfall)
}

func TestMeshReconcile_ParseProposalsAndTableBoundaries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	// Malformed JSON array and malformed YAML envelope in parseForkProposals.
	_, err := parseForkProposals([]byte("[{bad json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse JSON input")

	_, err = parseForkProposals([]byte("proposals:\n  - [unclosed"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse YAML input")

	// rawProposalToConsensus fails prop.Validate() on negative epoch.
	_, err = rawProposalToConsensus(reconcileProposalInput{
		ClusterID: "c1",
		StateHash: "h1",
		Epoch:     -1,
		Clock:     map[string]uint64{"n1": 1},
		Voters:    []string{"v1"},
	})
	require.Error(t, err)

	// renderReconcileTable includes Apply State File row when non-empty.
	table, err := renderReconcileTable(ReconcileReport{
		WinnerClusterID: "cluster-a",
		WinnerStateHash: "sha256:ok",
		WinnerEpoch:     3,
		Votes:           2,
		QuorumRequired:  2,
		TotalNodes:      3,
		TieBreak:        "quorum",
		HealedClock:     map[string]uint64{"n1": 2},
		WinningVoters:   []string{"v1", "v2"},
		Applied:         true,
		ApplyStateFile:  "/tmp/reconciled_state.json",
	})
	require.NoError(t, err)
	assert.Contains(t, table, "Apply State File:")
	assert.Contains(t, table, "/tmp/reconciled_state.json")
}
