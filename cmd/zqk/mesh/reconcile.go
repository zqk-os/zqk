package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/consensus"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagMeshTotalNodes     = "total-nodes"
	flagMeshDryRun         = "dry-run"
	flagMeshApplyStateFile = "apply-state-file"
	reconcileMinTotalNodes = 1
)

// ReconcileReport is the structured output of 'zqk mesh reconcile'.
type ReconcileReport struct {
	WinnerClusterID string            `json:"winner_cluster_id" yaml:"winner_cluster_id"`
	WinnerStateHash string            `json:"winner_state_hash" yaml:"winner_state_hash"`
	WinnerEpoch     int64             `json:"winner_epoch" yaml:"winner_epoch"`
	Votes           int               `json:"votes" yaml:"votes"`
	QuorumRequired  int               `json:"quorum_required" yaml:"quorum_required"`
	TotalNodes      int               `json:"total_nodes" yaml:"total_nodes"`
	TieBreak        string            `json:"tie_break" yaml:"tie_break"`
	HealedClock     map[string]uint64 `json:"healed_clock" yaml:"healed_clock"`
	WinningVoters   []string          `json:"winning_voters" yaml:"winning_voters"`
	DiscardedCount  int               `json:"discarded_count" yaml:"discarded_count"`
	DryRun          bool              `json:"dry_run" yaml:"dry_run"`
	Applied         bool              `json:"applied" yaml:"applied"`
	ApplyStateFile  string            `json:"apply_state_file,omitempty" yaml:"apply_state_file,omitempty"`
}

type reconcileProposalInput struct {
	ClusterID string            `json:"cluster_id" yaml:"cluster_id"`
	StateHash string            `json:"state_hash" yaml:"state_hash"`
	Epoch     int64             `json:"epoch" yaml:"epoch"`
	Clock     map[string]uint64 `json:"clock" yaml:"clock"`
	Payload   []byte            `json:"payload,omitempty" yaml:"payload,omitempty"`
	Voters    []string          `json:"voters" yaml:"voters"`
}

type reconcileInputEnvelope struct {
	Proposals []reconcileProposalInput `json:"proposals" yaml:"proposals"`
}

type reconcileOptions struct {
	inputPath      string
	totalNodes     int
	dryRun         bool
	applyStateFile string
	format         string
}

type persistedMeshState struct {
	StateHash string            `json:"state_hash"`
	Payload   []byte            `json:"payload,omitempty"`
	Clock     map[string]uint64 `json:"clock"`
}

type fileStateCheckpoint struct {
	Existed bool   `json:"existed"`
	Raw     []byte `json:"raw,omitempty"`
}

type fileBackedStateStore struct {
	path      string
	writeFunc func(path string, data []byte) error
}

func newFileBackedStateStore(path string) *fileBackedStateStore {
	return &fileBackedStateStore{
		path:      path,
		writeFunc: fileutil.WriteDurableSecureFile,
	}
}

func (s *fileBackedStateStore) Snapshot() ([]byte, error) {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return nil, errors.New("state file path cannot be empty")
	}
	raw, err := fileutil.ReadFile(s.path)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return json.Marshal(fileStateCheckpoint{Existed: false})
		}
		return nil, fmt.Errorf("read checkpoint state file %q: %w", s.path, err)
	}
	return json.Marshal(fileStateCheckpoint{Existed: true, Raw: raw})
}

func (s *fileBackedStateStore) Apply(stateHash string, payload []byte, healedClock *consensus.VectorClock) error {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return errors.New("state file path cannot be empty")
	}
	if strings.TrimSpace(stateHash) == "" {
		return consensus.ErrEmptyHash
	}
	if err := healedClock.Validate(); err != nil {
		return fmt.Errorf("invalid healed clock: %w", err)
	}
	state := persistedMeshState{
		StateHash: stateHash,
		Payload:   payload,
		Clock:     healedClock.Snapshot(),
	}
	encoded, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal reconciled state: %w", err)
	}
	writer := s.writeFunc
	if writer == nil {
		writer = fileutil.WriteDurableSecureFile
	}
	return writer(s.path, append(encoded, '\n'))
}

func (s *fileBackedStateStore) Restore(snapshot []byte) error {
	if s == nil || strings.TrimSpace(s.path) == "" {
		return errors.New("state file path cannot be empty")
	}
	if len(snapshot) == 0 {
		return errors.New("rollback checkpoint cannot be empty")
	}
	var cp fileStateCheckpoint
	if err := json.Unmarshal(snapshot, &cp); err != nil {
		return fmt.Errorf("decode rollback checkpoint: %w", err)
	}
	if !cp.Existed {
		if fileutil.Exists(s.path) {
			return fileutil.RemoveFile(s.path)
		}
		return nil
	}
	return fileutil.WriteDurableSecureFile(s.path, cp.Raw)
}

// NewReconcileCmd creates the 'zqk mesh reconcile' subcommand.
func NewReconcileCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMeshReconcileCommandBuilder()
	cmd.RunE = runReconcile
	return cmd
}

func parseReconcileOptions(cmd *cobra.Command) (reconcileOptions, error) {
	inputPath, err := cmd.Flags().GetString(flagMeshInput)
	if err != nil {
		return reconcileOptions{}, fmt.Errorf("reading --%s flag: %w", flagMeshInput, err)
	}
	totalNodes, err := cmd.Flags().GetInt(flagMeshTotalNodes)
	if err != nil {
		return reconcileOptions{}, fmt.Errorf("reading --%s flag: %w", flagMeshTotalNodes, err)
	}
	if totalNodes < reconcileMinTotalNodes {
		return reconcileOptions{}, fmt.Errorf("--%s must be >= %d (got %d)", flagMeshTotalNodes, reconcileMinTotalNodes, totalNodes)
	}
	dryRun, err := cmd.Flags().GetBool(flagMeshDryRun)
	if err != nil {
		return reconcileOptions{}, fmt.Errorf("reading --%s flag: %w", flagMeshDryRun, err)
	}
	applyPath, err := cmd.Flags().GetString(flagMeshApplyStateFile)
	if err != nil {
		return reconcileOptions{}, fmt.Errorf("reading --%s flag: %w", flagMeshApplyStateFile, err)
	}
	rawFormat, err := cmd.Flags().GetString(flagMeshFormat)
	if err != nil {
		return reconcileOptions{}, fmt.Errorf("reading --%s flag: %w", flagMeshFormat, err)
	}
	format, err := validateMeshFormat(rawFormat)
	if err != nil {
		return reconcileOptions{}, err
	}
	return reconcileOptions{
		inputPath:      inputPath,
		totalNodes:     totalNodes,
		dryRun:         dryRun,
		applyStateFile: strings.TrimSpace(applyPath),
		format:         format,
	}, nil
}

func runReconcile(cmd *cobra.Command, _ []string) error {
	opts, err := parseReconcileOptions(cmd)
	if err != nil {
		return err
	}
	rawBytes, err := readMeshInputBytes(cmd, opts.inputPath)
	if err != nil {
		return err
	}
	proposals, err := parseForkProposals(rawBytes)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	report, err := executeReconcile(ctx, opts, proposals, nil)
	if err != nil {
		return err
	}
	if handled, err := writeMeshStructured(cmd, opts.format, report); handled {
		return err
	}
	tableText, err := renderReconcileTable(report)
	if err != nil {
		return err
	}
	return writeMeshBytes(cmd, []byte(tableText))
}

func executeReconcile(
	ctx context.Context,
	opts reconcileOptions,
	proposals []*consensus.ForkProposal,
	storeOverride consensus.StateStore,
) (ReconcileReport, error) {
	reconciler, err := consensus.NewSplitBrainReconciler(opts.totalNodes)
	if err != nil {
		return ReconcileReport{}, err
	}

	var (
		res     *consensus.ReconciliationResult
		applied bool
	)
	if opts.dryRun || opts.applyStateFile == "" {
		res, err = reconciler.ArbitrateFork(ctx, proposals)
		if err != nil {
			return ReconcileReport{}, err
		}
	} else {
		store := storeOverride
		if store == nil {
			store = newFileBackedStateStore(opts.applyStateFile)
		}
		txRec, err := consensus.NewTransactionalReconciler(nil, reconciler, store, nil)
		if err != nil {
			return ReconcileReport{}, err
		}
		res, err = txRec.ReconcileWithRollback(ctx, proposals)
		if err != nil {
			return ReconcileReport{}, err
		}
		applied = true
	}

	return buildReconcileReport(res, opts, applied), nil
}

func buildReconcileReport(res *consensus.ReconciliationResult, opts reconcileOptions, applied bool) ReconcileReport {
	return ReconcileReport{
		WinnerClusterID: res.Winner.ClusterID,
		WinnerStateHash: res.Winner.StateHash,
		WinnerEpoch:     res.Winner.Epoch,
		Votes:           res.WinningVotes,
		QuorumRequired:  res.QuorumThreshold,
		TotalNodes:      res.TotalNodes,
		TieBreak:        res.DeterministicTieBreak,
		HealedClock:     res.HealedClock.Snapshot(),
		WinningVoters:   res.Winner.Voters,
		DiscardedCount:  len(res.Discarded),
		DryRun:          opts.dryRun,
		Applied:         applied,
		ApplyStateFile:  opts.applyStateFile,
	}
}

func parseForkProposals(data []byte) ([]*consensus.ForkProposal, error) {
	trimmed := bytes.TrimSpace(data)
	var rawList []reconcileProposalInput
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := unmarshalMeshInput(trimmed, &rawList); err != nil {
			return nil, err
		}
	} else {
		var env reconcileInputEnvelope
		if err := unmarshalMeshInput(trimmed, &env); err != nil {
			return nil, err
		}
		rawList = env.Proposals
	}

	if len(rawList) == 0 {
		return nil, errors.New("proposal batch must contain at least one fork proposal")
	}

	proposals := make([]*consensus.ForkProposal, 0, len(rawList))
	for idx, raw := range rawList {
		prop, err := rawProposalToConsensus(raw)
		if err != nil {
			return nil, fmt.Errorf("proposal[%d]: %w", idx, err)
		}
		proposals = append(proposals, prop)
	}
	return proposals, nil
}

func rawProposalToConsensus(raw reconcileProposalInput) (*consensus.ForkProposal, error) {
	if raw.Clock == nil {
		return nil, errors.New("vector clock is required")
	}
	vc, err := consensus.NewVectorClockFromMap(raw.Clock)
	if err != nil {
		return nil, fmt.Errorf("invalid vector clock: %w", err)
	}
	prop := &consensus.ForkProposal{
		ClusterID: raw.ClusterID,
		StateHash: raw.StateHash,
		Epoch:     raw.Epoch,
		Clock:     vc,
		Payload:   raw.Payload,
		Voters:    raw.Voters,
	}
	if err := prop.Validate(); err != nil {
		return nil, err
	}
	return prop, nil
}

func renderReconcileTable(report ReconcileReport) (string, error) {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, meshTabMinWidth, meshTabWidth, meshTabPadding, meshTabPadChar, 0)
	rows := [][2]string{
		{"Winner Cluster:", report.WinnerClusterID},
		{"Winner State Hash:", report.WinnerStateHash},
		{"Winner Epoch:", fmt.Sprintf("%d", report.WinnerEpoch)},
		{"Votes:", fmt.Sprintf("%d / %d (quorum=%d)", report.Votes, report.TotalNodes, report.QuorumRequired)},
		{"Tie-Break:", report.TieBreak},
		{"Healed Clock:", formatVectorClockSummary(report.HealedClock)},
		{"Winning Voters:", strings.Join(report.WinningVoters, ", ")},
		{"Discarded Proposals:", fmt.Sprintf("%d", report.DiscardedCount)},
		{"Dry Run:", fmt.Sprintf("%t", report.DryRun)},
		{"Applied:", fmt.Sprintf("%t", report.Applied)},
	}
	if report.ApplyStateFile != "" {
		rows = append(rows, [2]string{"Apply State File:", report.ApplyStateFile})
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(tw, "%s\t%s\n", row[0], row[1]); err != nil {
			return "", err
		}
	}
	if err := tw.Flush(); err != nil {
		return "", err
	}
	return buf.String(), nil
}
