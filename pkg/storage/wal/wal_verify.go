package wal

import (
	"bufio"
	"bytes"
	"os"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	WALAnomalyDuplicate   = "duplicate"
	WALAnomalyBackward    = "backward"
	WALAnomalyNonPositive = "non_positive"
	WALAnomalyMalformed   = "malformed"
)

// WALSequenceAnomaly describes a single sequence or parse anomaly in object.wal.
type WALSequenceAnomaly struct {
	Line    int    `json:"line" yaml:"line"`
	Type    string `json:"type" yaml:"type"`
	Seq     int64  `json:"seq,omitempty" yaml:"seq,omitempty"`
	PrevSeq int64  `json:"prev_seq,omitempty" yaml:"prev_seq,omitempty"`
	Op      string `json:"op,omitempty" yaml:"op,omitempty"`
	Kind    string `json:"kind,omitempty" yaml:"kind,omitempty"`
	ID      string `json:"id,omitempty" yaml:"id,omitempty"`
}

// WALSequenceReport summarizes a read-only scan of object.wal for sequence anomalies.
type WALSequenceReport struct {
	ProjectRoot      string               `json:"project_root" yaml:"project_root"`
	WALPath          string               `json:"wal_path" yaml:"wal_path"`
	Exists           bool                 `json:"exists" yaml:"exists"`
	Healthy          bool                 `json:"healthy" yaml:"healthy"`
	TotalRecords     int                  `json:"total_records" yaml:"total_records"`
	MalformedLines   int                  `json:"malformed_lines" yaml:"malformed_lines"`
	DuplicateCount   int                  `json:"duplicate_count" yaml:"duplicate_count"`
	BackwardCount    int                  `json:"backward_count" yaml:"backward_count"`
	NonPositiveCount int                  `json:"non_positive_count" yaml:"non_positive_count"`
	MinSeq           int64                `json:"min_seq" yaml:"min_seq"`
	MaxSeq           int64                `json:"max_seq" yaml:"max_seq"`
	Anomalies        []WALSequenceAnomaly `json:"anomalies" yaml:"anomalies"`
}

type walSequenceState struct {
	seen    map[int64]bool
	prevSeq int64
	hasPrev bool
}

// VerifyObjectWALSequences scans object.wal in read-only mode and reports any duplicate,
// backward, non-positive sequence numbers, or malformed lines.
func VerifyObjectWALSequences(projectRoot string) (*WALSequenceReport, error) {
	if projectRoot == emptyValue {
		return nil, errfmt.Errorf("project root is required")
	}
	walPath := GetWALPath(projectRoot)
	report := &WALSequenceReport{
		ProjectRoot: projectRoot,
		WALPath:     walPath,
		Healthy:     true,
		Anomalies:   []WALSequenceAnomaly{},
	}

	f, err := os.Open(walPath) //nolint:gosec // G304: path is derived from projectRoot + constant
	if err != nil {
		if fileutil.IsNotExist(err) {
			return report, nil
		}
		return nil, errfmt.Newf("failed to open object WAL").Wrap(err)
	}
	defer func() {
		logging.LogSwallowedError(f.Close())
	}()
	report.Exists = true

	if err := scanWALSequenceFile(f, report); err != nil {
		return nil, err
	}

	report.Healthy = report.DuplicateCount == 0 &&
		report.BackwardCount == 0 &&
		report.NonPositiveCount == 0 &&
		report.MalformedLines == 0
	return report, nil
}

// scanWALSequenceFile reads WAL lines from f and records sequence statistics and anomalies into report.
func scanWALSequenceFile(f *os.File, report *WALSequenceReport) error {
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, DefaultWALScanBufferSize), MaxWALLineSize)

	state := &walSequenceState{seen: make(map[int64]bool)}
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		recs, parseErr := ParseWALLine(raw)
		if parseErr != nil {
			report.MalformedLines++
			report.Anomalies = append(report.Anomalies, WALSequenceAnomaly{
				Line: lineNum,
				Type: WALAnomalyMalformed,
			})
			continue
		}
		for _, rec := range recs {
			recordWALSequenceEntry(rec, lineNum, state, report)
		}
	}
	if err := scanner.Err(); err != nil {
		return errfmt.Newf("failed to scan object WAL").Wrap(err)
	}
	return nil
}

// recordWALSequenceEntry updates sequence bounds and records any anomalies for a single WAL record.
func recordWALSequenceEntry(rec *WALRecord, lineNum int, state *walSequenceState, report *WALSequenceReport) {
	if rec == nil {
		return
	}
	report.TotalRecords++
	if report.MinSeq == 0 || rec.Seq < report.MinSeq {
		report.MinSeq = rec.Seq
	}
	if rec.Seq > report.MaxSeq {
		report.MaxSeq = rec.Seq
	}
	if rec.Seq <= 0 {
		report.NonPositiveCount++
		appendWALSequenceAnomaly(report, lineNum, WALAnomalyNonPositive, rec, state.prevSeq)
	}
	if state.seen[rec.Seq] {
		report.DuplicateCount++
		appendWALSequenceAnomaly(report, lineNum, WALAnomalyDuplicate, rec, state.prevSeq)
	}
	if state.hasPrev && rec.Seq < state.prevSeq {
		report.BackwardCount++
		appendWALSequenceAnomaly(report, lineNum, WALAnomalyBackward, rec, state.prevSeq)
	}
	state.seen[rec.Seq] = true
	state.prevSeq = rec.Seq
	state.hasPrev = true
}

// appendWALSequenceAnomaly appends a sequence anomaly entry for rec to report.
func appendWALSequenceAnomaly(report *WALSequenceReport, lineNum int, anomalyType string, rec *WALRecord, prevSeq int64) {
	report.Anomalies = append(report.Anomalies, WALSequenceAnomaly{
		Line:    lineNum,
		Type:    anomalyType,
		Seq:     rec.Seq,
		PrevSeq: prevSeq,
		Op:      rec.Op,
		Kind:    rec.Kind,
		ID:      rec.ID,
	})
}
