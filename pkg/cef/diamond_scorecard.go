package cef

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Supported CEF Diamond Scale scorecard versions.
const (
	CEFVersion010 = "0.1.0"
	CEFVersion020 = "0.2.0"
)

// CoreAxes lists the eight mandatory Diamond Scale axes in stable report order.
var CoreAxes = []string{"RDB", "MNT", "TST", "REL", "OBS", "RCV", "SEC", "ROB"}

// AxisGrade is one Diamond Scale axis rating with confidence and driver findings.
type AxisGrade struct {
	Grade      int      `json:"grade"`
	Confidence float64  `json:"confidence"`
	Drivers    []string `json:"drivers"`
	Notes      string   `json:"notes,omitempty"`
}

// DiamondScorecard is the CEF multi-axis scorecard (schemas/scorecard.schema.json).
type DiamondScorecard struct {
	CEFVersion      string               `json:"cef_version"`
	AssessedAt      string               `json:"assessed_at"`
	RepoFingerprint string               `json:"repo_fingerprint,omitempty"`
	Axes            map[string]AxisGrade `json:"axes"`
	OptionalAxes    map[string]AxisGrade `json:"optional_axes,omitempty"`
	Integrator      string               `json:"integrator,omitempty"`
	Notes           string               `json:"notes,omitempty"`
}

// ParseDiamondScorecard decodes and validates a CEF diamond scorecard payload.
func ParseDiamondScorecard(raw []byte) (*DiamondScorecard, error) {
	var sc DiamondScorecard
	if err := json.Unmarshal(raw, &sc); err != nil {
		return nil, errfmt.Errorf("parse diamond scorecard: %w", err)
	}
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	return &sc, nil
}

// EmitDiamondScorecard marshals a validated scorecard to indented JSON.
func EmitDiamondScorecard(sc *DiamondScorecard) ([]byte, error) {
	if sc == nil {
		return nil, errfmt.Errorf("diamond scorecard must not be nil")
	}
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return nil, errfmt.Errorf("emit diamond scorecard: %w", err)
	}
	return append(data, '\n'), nil
}

// LoadDiamondScorecardFile reads and validates a scorecard.json from disk.
func LoadDiamondScorecardFile(path string) (*DiamondScorecard, error) {
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		return nil, errfmt.Errorf("load diamond scorecard %s: %w", path, err)
	}
	return ParseDiamondScorecard(raw)
}

// WriteDiamondScorecardFile atomically writes a validated scorecard.json.
func WriteDiamondScorecardFile(path string, sc *DiamondScorecard) error {
	data, err := EmitDiamondScorecard(sc)
	if err != nil {
		return err
	}
	if err := fileutil.WriteSecureFile(path, data); err != nil {
		return errfmt.Errorf("write diamond scorecard %s: %w", path, err)
	}
	return nil
}

// Validate enforces CEF version support, core-axis presence, and grade bounds.
func (sc *DiamondScorecard) Validate() error {
	if sc == nil {
		return errfmt.Errorf("diamond scorecard must not be nil")
	}
	switch sc.CEFVersion {
	case CEFVersion010, CEFVersion020:
	default:
		return errfmt.Errorf("unsupported cef_version %q (supported: %s, %s)", sc.CEFVersion, CEFVersion010, CEFVersion020)
	}
	if sc.AssessedAt == "" {
		return errfmt.Errorf("assessed_at is required")
	}
	if sc.Axes == nil {
		return errfmt.Errorf("axes is required")
	}
	for _, axis := range CoreAxes {
		grade, ok := sc.Axes[axis]
		if !ok {
			return errfmt.Errorf("missing required axis %s", axis)
		}
		if err := grade.validate(axis); err != nil {
			return err
		}
	}
	for axis, grade := range sc.OptionalAxes {
		if err := grade.validate(axis); err != nil {
			return err
		}
	}
	return nil
}

func (g AxisGrade) validate(axis string) error {
	if g.Grade < 1 || g.Grade > 5 {
		return errfmt.Errorf("axis %s grade %d out of range [1,5]", axis, g.Grade)
	}
	if g.Confidence < 0 || g.Confidence > 1 {
		return errfmt.Errorf("axis %s confidence %v out of range [0,1]", axis, g.Confidence)
	}
	if len(g.Drivers) == 0 {
		return errfmt.Errorf("axis %s requires at least one driver", axis)
	}
	if len(g.Drivers) > 5 {
		return errfmt.Errorf("axis %s drivers exceed max of 5", axis)
	}
	return nil
}

// EnvelopeMin returns the minimum grade across the eight core axes.
func (sc *DiamondScorecard) EnvelopeMin() int {
	if sc == nil || len(sc.Axes) == 0 {
		return 0
	}
	minGrade := 5
	for _, axis := range CoreAxes {
		g, ok := sc.Axes[axis]
		if !ok {
			continue
		}
		if g.Grade < minGrade {
			minGrade = g.Grade
		}
	}
	return minGrade
}

// CompareDiamondScorecards returns per-axis grade deltas (current - baseline).
func CompareDiamondScorecards(baseline, current *DiamondScorecard) (map[string]int, error) {
	if baseline == nil || current == nil {
		return nil, errfmt.Errorf("baseline and current scorecards are required")
	}
	if err := baseline.Validate(); err != nil {
		return nil, errfmt.Errorf("baseline: %w", err)
	}
	if err := current.Validate(); err != nil {
		return nil, errfmt.Errorf("current: %w", err)
	}
	delta := make(map[string]int, len(CoreAxes))
	for _, axis := range CoreAxes {
		delta[axis] = current.Axes[axis].Grade - baseline.Axes[axis].Grade
	}
	return delta, nil
}

// MatrixRow renders the stable CSV column values for CEF_DIAMOND_SCORECARD_MATRIX.csv.
func (sc *DiamondScorecard) MatrixRow() []string {
	if sc == nil {
		return nil
	}
	row := make([]string, 0, len(CoreAxes)+1)
	for _, axis := range CoreAxes {
		row = append(row, fmt.Sprintf("%d", sc.Axes[axis].Grade))
	}
	row = append(row, fmt.Sprintf("%d", sc.EnvelopeMin()))
	return row
}

// SortedOptionalAxes returns optional axis IDs in lexical order for stable docs.
func (sc *DiamondScorecard) SortedOptionalAxes() []string {
	if sc == nil || len(sc.OptionalAxes) == 0 {
		return nil
	}
	ids := make([]string, 0, len(sc.OptionalAxes))
	for id := range sc.OptionalAxes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
