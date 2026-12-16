package mesh

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/consensus"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

const (
	meshFormatTable = "table"
	meshFormatJSON  = "json"
	meshFormatYAML  = "yaml"
	meshFormatYML   = "yml"
	meshInputStdin  = "-"

	flagMeshInput  = "input"
	flagMeshFormat = "format"

	quorumStatusHealthy      = "healthy"
	quorumStatusForkDetected = "fork_detected"
	quorumStatusEquivocation = "equivocation"

	meshTabMinWidth = 2
	meshTabWidth    = 2
	meshTabPadding  = 2
	meshTabPadChar  = ' '
)

// QuorumPartitionView is the serialized representation of a partition in a quorum inspection report.
type QuorumPartitionView struct {
	ClusterID   string            `json:"cluster_id" yaml:"cluster_id"`
	PartitionID string            `json:"partition_id" yaml:"partition_id"`
	StateHash   string            `json:"state_hash" yaml:"state_hash"`
	Epoch       int64             `json:"epoch" yaml:"epoch"`
	Clock       map[string]uint64 `json:"clock" yaml:"clock"`
	ObservedAt  *time.Time        `json:"observed_at,omitempty" yaml:"observed_at,omitempty"`
}

// QuorumForkView describes a causal fork or same-clock equivocation pair detected between two partitions.
type QuorumForkView struct {
	LeftClusterID    string `json:"left_cluster_id" yaml:"left_cluster_id"`
	LeftPartitionID  string `json:"left_partition_id" yaml:"left_partition_id"`
	LeftStateHash    string `json:"left_state_hash" yaml:"left_state_hash"`
	LeftEpoch        int64  `json:"left_epoch" yaml:"left_epoch"`
	RightClusterID   string `json:"right_cluster_id" yaml:"right_cluster_id"`
	RightPartitionID string `json:"right_partition_id" yaml:"right_partition_id"`
	RightStateHash   string `json:"right_state_hash" yaml:"right_state_hash"`
	RightEpoch       int64  `json:"right_epoch" yaml:"right_epoch"`
	Relation         string `json:"relation" yaml:"relation"`
	Equivocation     bool   `json:"equivocation" yaml:"equivocation"`
	Reason           string `json:"reason" yaml:"reason"`
}

// QuorumReport is the structured output of 'zqk mesh quorum'.
type QuorumReport struct {
	Status         string                `json:"status" yaml:"status"`
	PartitionCount int                   `json:"partition_count" yaml:"partition_count"`
	ForkCount      int                   `json:"fork_count" yaml:"fork_count"`
	Partitions     []QuorumPartitionView `json:"partitions" yaml:"partitions"`
	Forks          []QuorumForkView      `json:"forks" yaml:"forks"`
}

type quorumPartitionInput struct {
	ClusterID   string            `json:"cluster_id" yaml:"cluster_id"`
	PartitionID string            `json:"partition_id" yaml:"partition_id"`
	StateHash   string            `json:"state_hash" yaml:"state_hash"`
	Epoch       int64             `json:"epoch" yaml:"epoch"`
	Clock       map[string]uint64 `json:"clock" yaml:"clock"`
	ObservedAt  *time.Time        `json:"observed_at,omitempty" yaml:"observed_at,omitempty"`
	Payload     []byte            `json:"payload,omitempty" yaml:"payload,omitempty"`
}

type quorumInputEnvelope struct {
	Partitions []quorumPartitionInput `json:"partitions" yaml:"partitions"`
}

// NewQuorumCmd creates the 'zqk mesh quorum' subcommand.
func NewQuorumCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMeshQuorumCommandBuilder()
	cmd.RunE = runQuorum
	return cmd
}

func runQuorum(cmd *cobra.Command, _ []string) error {
	inputPath, err := cmd.Flags().GetString(flagMeshInput)
	if err != nil {
		return fmt.Errorf("reading --%s flag: %w", flagMeshInput, err)
	}
	rawFormat, err := cmd.Flags().GetString(flagMeshFormat)
	if err != nil {
		return fmt.Errorf("reading --%s flag: %w", flagMeshFormat, err)
	}
	format, err := validateMeshFormat(rawFormat)
	if err != nil {
		return err
	}

	rawBytes, err := readMeshInputBytes(cmd, inputPath)
	if err != nil {
		return err
	}
	states, err := parsePartitionStates(rawBytes)
	if err != nil {
		return err
	}

	detector := consensus.NewForkDetector()
	for idx, state := range states {
		if err := detector.RecordPartitionState(state); err != nil {
			return fmt.Errorf("partition[%d] invalid: %w", idx, err)
		}
	}

	report := buildQuorumReport(detector)
	if handled, err := writeMeshStructured(cmd, format, report); handled {
		return err
	}
	tableText, err := renderQuorumTable(report)
	if err != nil {
		return err
	}
	return writeMeshBytes(cmd, []byte(tableText))
}

func writeMeshBytes(cmd *cobra.Command, data []byte) error {
	_, err := cmd.OutOrStdout().Write(data)
	return err
}

func validateMeshFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", meshFormatTable:
		return meshFormatTable, nil
	case meshFormatJSON:
		return meshFormatJSON, nil
	case meshFormatYAML, meshFormatYML:
		return meshFormatYAML, nil
	default:
		return "", fmt.Errorf("unsupported --%s %q: expected table, json, or yaml", flagMeshFormat, raw)
	}
}

func readMeshInputBytes(cmd *cobra.Command, inputPath string) ([]byte, error) {
	trimmed := strings.TrimSpace(inputPath)
	if trimmed == "" {
		return nil, fmt.Errorf("--%s is required (provide a JSON/YAML file path or '-' for stdin)", flagMeshInput)
	}
	var (
		data []byte
		err  error
	)
	if trimmed == meshInputStdin {
		data, err = io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return nil, fmt.Errorf("reading stdin: %w", err)
		}
	} else {
		data, err = fileutil.ReadFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("reading input file %q: %w", trimmed, err)
		}
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("input snapshot is empty")
	}
	return data, nil
}

func unmarshalMeshInput(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("input payload is empty")
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, dst); err != nil {
			return fmt.Errorf("parse JSON input: %w", err)
		}
		return nil
	}
	if err := yaml.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("parse YAML input: %w", err)
	}
	return nil
}

func parsePartitionStates(data []byte) ([]*consensus.PartitionState, error) {
	trimmed := bytes.TrimSpace(data)
	var rawPartitions []quorumPartitionInput
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := unmarshalMeshInput(trimmed, &rawPartitions); err != nil {
			return nil, err
		}
	} else {
		var env quorumInputEnvelope
		if err := unmarshalMeshInput(trimmed, &env); err != nil {
			return nil, err
		}
		rawPartitions = env.Partitions
	}

	if len(rawPartitions) == 0 {
		return nil, errors.New("partition snapshot must contain at least one partition")
	}

	states := make([]*consensus.PartitionState, 0, len(rawPartitions))
	for idx, raw := range rawPartitions {
		ps, err := rawPartitionToState(raw)
		if err != nil {
			return nil, fmt.Errorf("partition[%d]: %w", idx, err)
		}
		states = append(states, ps)
	}
	return states, nil
}

func rawPartitionToState(raw quorumPartitionInput) (*consensus.PartitionState, error) {
	if raw.Clock == nil {
		return nil, errors.New("vector clock is required")
	}
	vc, err := consensus.NewVectorClockFromMap(raw.Clock)
	if err != nil {
		return nil, fmt.Errorf("invalid vector clock: %w", err)
	}
	state := &consensus.PartitionState{
		ClusterID:   raw.ClusterID,
		PartitionID: raw.PartitionID,
		StateHash:   raw.StateHash,
		Epoch:       raw.Epoch,
		Clock:       vc,
		Payload:     raw.Payload,
	}
	if raw.ObservedAt != nil {
		state.ObservedAt = raw.ObservedAt.UTC()
	}
	if err := state.Validate(); err != nil {
		return nil, err
	}
	return state, nil
}

func buildQuorumReport(detector *consensus.ForkDetector) QuorumReport {
	forkReport := detector.DetectForks()
	partitions := make([]QuorumPartitionView, 0, len(forkReport.Partitions))
	for _, p := range forkReport.Partitions {
		view := QuorumPartitionView{
			ClusterID:   p.ClusterID,
			PartitionID: p.PartitionID,
			StateHash:   p.StateHash,
			Epoch:       p.Epoch,
			Clock:       p.Clock.Snapshot(),
		}
		if !p.ObservedAt.IsZero() {
			ts := p.ObservedAt.UTC()
			view.ObservedAt = &ts
		}
		partitions = append(partitions, view)
	}

	forks := make([]QuorumForkView, 0, len(forkReport.Divergences))
	hasEquivocation := false
	for _, div := range forkReport.Divergences {
		isEquiv := div.Relation == consensus.CausalEqual
		if isEquiv {
			hasEquivocation = true
		}
		forks = append(forks, QuorumForkView{
			LeftClusterID:    div.Left.ClusterID,
			LeftPartitionID:  div.Left.PartitionID,
			LeftStateHash:    div.Left.StateHash,
			LeftEpoch:        div.Left.Epoch,
			RightClusterID:   div.Right.ClusterID,
			RightPartitionID: div.Right.PartitionID,
			RightStateHash:   div.Right.StateHash,
			RightEpoch:       div.Right.Epoch,
			Relation:         div.Relation.String(),
			Equivocation:     isEquiv,
			Reason:           div.Reason,
		})
	}

	status := quorumStatusHealthy
	if hasEquivocation {
		status = quorumStatusEquivocation
	} else if len(forks) > 0 {
		status = quorumStatusForkDetected
	}

	return QuorumReport{
		Status:         status,
		PartitionCount: len(partitions),
		ForkCount:      len(forks),
		Partitions:     partitions,
		Forks:          forks,
	}
}

func writeMeshStructured(cmd *cobra.Command, format string, payload any) (bool, error) {
	switch format {
	case meshFormatJSON:
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return true, fmt.Errorf("marshal JSON output: %w", err)
		}
		return true, writeMeshBytes(cmd, append(encoded, '\n'))
	case meshFormatYAML:
		encoded, err := yaml.Marshal(payload)
		if err != nil {
			return true, fmt.Errorf("marshal YAML output: %w", err)
		}
		return true, writeMeshBytes(cmd, encoded)
	default:
		return false, nil
	}
}

func formatVectorClockSummary(clock map[string]uint64) string {
	if len(clock) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(clock))
	for k := range clock {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s:%d", k, clock[k]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func renderQuorumTable(report QuorumReport) (string, error) {
	var buf bytes.Buffer
	if _, err := fmt.Fprintf(&buf, "Quorum Status: %s (partitions=%d, forks=%d)\n",
		report.Status, report.PartitionCount, report.ForkCount); err != nil {
		return "", err
	}
	if err := writePartitionsTable(&buf, report.Partitions); err != nil {
		return "", err
	}
	if len(report.Forks) > 0 {
		if err := writeForksTable(&buf, report.Forks); err != nil {
			return "", err
		}
	}
	return buf.String(), nil
}

func writePartitionsTable(buf *bytes.Buffer, partitions []QuorumPartitionView) error {
	if _, err := fmt.Fprintln(buf, "\nPartitions:"); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(buf, meshTabMinWidth, meshTabWidth, meshTabPadding, meshTabPadChar, 0)
	if _, err := fmt.Fprintln(tw, "CLUSTER\tPARTITION\tEPOCH\tSTATE HASH\tCLOCK"); err != nil {
		return err
	}
	for _, p := range partitions {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n",
			p.ClusterID, p.PartitionID, p.Epoch, p.StateHash, formatVectorClockSummary(p.Clock)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeForksTable(buf *bytes.Buffer, forks []QuorumForkView) error {
	if _, err := fmt.Fprintln(buf, "\nDetected Forks:"); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(buf, meshTabMinWidth, meshTabWidth, meshTabPadding, meshTabPadChar, 0)
	if _, err := fmt.Fprintln(tw, "LEFT\tRIGHT\tRELATION\tEQUIVOCATION\tREASON"); err != nil {
		return err
	}
	for _, f := range forks {
		leftRef := f.LeftClusterID + "/" + f.LeftPartitionID
		rightRef := f.RightClusterID + "/" + f.RightPartitionID
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\n",
			leftRef, rightRef, f.Relation, f.Equivocation, f.Reason); err != nil {
			return err
		}
	}
	return tw.Flush()
}
