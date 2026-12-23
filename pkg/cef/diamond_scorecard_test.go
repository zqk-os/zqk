package cef

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDiamondScorecard_ParseEmitRoundTrip_V020(t *testing.T) {
	t.Parallel()

	raw := []byte(`{
  "cef_version": "0.2.0",
  "assessed_at": "2026-12-18T04:00:00Z",
  "repo_fingerprint": "abcdef0123456789",
  "integrator": "role:integrator",
  "notes": "post-hardening remesure",
  "axes": {
    "RDB": {"grade": 3, "confidence": 0.8, "drivers": ["F-ARCH-005"], "notes": "stable"},
    "MNT": {"grade": 3, "confidence": 0.8, "drivers": ["F-ARCH-001"], "notes": "residual"},
    "TST": {"grade": 3, "confidence": 0.85, "drivers": ["F-TST-004"], "notes": "improved"},
    "REL": {"grade": 4, "confidence": 0.9, "drivers": ["F-CONC-001"], "notes": "queues fixed"},
    "OBS": {"grade": 4, "confidence": 0.9, "drivers": ["F-OBS-001"], "notes": "honest telemetry"},
    "RCV": {"grade": 3, "confidence": 0.85, "drivers": ["F-REL-006"], "notes": "hardened"},
    "SEC": {"grade": 4, "confidence": 0.9, "drivers": ["F-SEC-001"], "notes": "P0 sealed"},
    "ROB": {"grade": 3, "confidence": 0.85, "drivers": ["F-CONC-011"], "notes": "supervision"}
  },
  "optional_axes": {
    "CMP": {"grade": 3, "confidence": 0.8, "drivers": ["F-UX-001"], "notes": "partial"}
  }
}`)

	sc, err := ParseDiamondScorecard(raw)
	if err != nil {
		t.Fatalf("ParseDiamondScorecard: %v", err)
	}
	if sc.CEFVersion != CEFVersion020 {
		t.Fatalf("cef_version: got %q want %q", sc.CEFVersion, CEFVersion020)
	}
	if got := sc.EnvelopeMin(); got != 3 {
		t.Fatalf("EnvelopeMin: got %d want 3", got)
	}

	emitted, err := EmitDiamondScorecard(sc)
	if err != nil {
		t.Fatalf("EmitDiamondScorecard: %v", err)
	}
	var again map[string]any
	if err := json.Unmarshal(emitted, &again); err != nil {
		t.Fatalf("re-parse emitted JSON: %v", err)
	}
	if again["cef_version"] != CEFVersion020 {
		t.Fatalf("emitted cef_version: got %v", again["cef_version"])
	}

	roundTrip, err := ParseDiamondScorecard(emitted)
	if err != nil {
		t.Fatalf("ParseDiamondScorecard(emitted): %v", err)
	}
	if roundTrip.Axes["SEC"].Grade != 4 {
		t.Fatalf("SEC grade: got %d want 4", roundTrip.Axes["SEC"].Grade)
	}
	if roundTrip.OptionalAxes["CMP"].Grade != 3 {
		t.Fatalf("CMP grade: got %d want 3", roundTrip.OptionalAxes["CMP"].Grade)
	}
}

func TestDiamondScorecard_RejectsUnsupportedVersionAndMissingAxes(t *testing.T) {
	t.Parallel()

	if _, err := ParseDiamondScorecard([]byte(`{"cef_version":"9.9.9","assessed_at":"t","axes":{}}`)); err == nil {
		t.Fatal("expected unsupported version error")
	}
	if _, err := ParseDiamondScorecard([]byte(`{"cef_version":"0.2.0","assessed_at":"t","axes":{"RDB":{"grade":3,"confidence":0.5,"drivers":["x"]}}}`)); err == nil {
		t.Fatal("expected missing required axis error")
	}
	if _, err := EmitDiamondScorecard(nil); err == nil {
		t.Fatal("expected nil scorecard emit error")
	}
}

func TestDiamondScorecard_CompareBaselineDelta(t *testing.T) {
	t.Parallel()

	baseline := &DiamondScorecard{
		CEFVersion: CEFVersion010,
		AssessedAt: "2026-12-17T05:56:54Z",
		Axes: map[string]AxisGrade{
			"RDB": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-ARCH-005"}},
			"MNT": {Grade: 2, Confidence: 0.9, Drivers: []string{"F-ARCH-001"}},
			"TST": {Grade: 2, Confidence: 0.9, Drivers: []string{"F-TST-001"}},
			"REL": {Grade: 2, Confidence: 0.9, Drivers: []string{"F-CONC-001"}},
			"OBS": {Grade: 2, Confidence: 0.9, Drivers: []string{"F-OBS-001"}},
			"RCV": {Grade: 2, Confidence: 0.85, Drivers: []string{"F-REL-006"}},
			"SEC": {Grade: 1, Confidence: 0.95, Drivers: []string{"F-SEC-001"}},
			"ROB": {Grade: 2, Confidence: 0.85, Drivers: []string{"F-CONC-011"}},
		},
	}
	current := &DiamondScorecard{
		CEFVersion: CEFVersion020,
		AssessedAt: "2026-12-18T04:00:00Z",
		Axes: map[string]AxisGrade{
			"RDB": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-ARCH-005"}},
			"MNT": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-ARCH-001"}},
			"TST": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-TST-004"}},
			"REL": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-CONC-001"}},
			"OBS": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-OBS-001"}},
			"RCV": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-REL-006"}},
			"SEC": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-SEC-001"}},
			"ROB": {Grade: 3, Confidence: 0.85, Drivers: []string{"F-CONC-011"}},
		},
	}

	delta, err := CompareDiamondScorecards(baseline, current)
	if err != nil {
		t.Fatalf("CompareDiamondScorecards: %v", err)
	}
	if delta["SEC"] != 3 {
		t.Fatalf("SEC delta: got %d want 3", delta["SEC"])
	}
	if delta["RDB"] != 0 {
		t.Fatalf("RDB delta: got %d want 0", delta["RDB"])
	}
	if delta["REL"] != 2 {
		t.Fatalf("REL delta: got %d want 2", delta["REL"])
	}
}

func TestDiamondScorecard_LoadPublishedV020Artifact(t *testing.T) {
	t.Parallel()

	path := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_HARDENING_SCORECARD.json")
	sc, err := LoadDiamondScorecardFile(path)
	if err != nil {
		t.Fatalf("LoadDiamondScorecardFile(%s): %v", path, err)
	}
	if sc.CEFVersion != CEFVersion020 {
		t.Fatalf("cef_version: got %q want %q", sc.CEFVersion, CEFVersion020)
	}
	if sc.EnvelopeMin() != 3 {
		t.Fatalf("EnvelopeMin: got %d want 3", sc.EnvelopeMin())
	}
	if sc.Axes["SEC"].Grade != 4 {
		t.Fatalf("SEC: got %d want 4", sc.Axes["SEC"].Grade)
	}

	baselinePath := filepath.Join("..", "..", "docs", "quality", "cef-runs", "2026-12-16-HARDENING-AUDIT", "scorecard.json")
	if !fileutil.Exists(baselinePath) {
		t.Skip("baseline scorecard unavailable in this checkout (gitignored cef-runs)")
	}
	baseline, err := LoadDiamondScorecardFile(baselinePath)
	if err != nil {
		t.Fatalf("LoadDiamondScorecardFile(%s): %v", baselinePath, err)
	}
	delta, err := CompareDiamondScorecards(baseline, sc)
	if err != nil {
		t.Fatalf("CompareDiamondScorecards: %v", err)
	}
	if delta["SEC"] != 3 {
		t.Fatalf("SEC delta vs baseline: got %d want 3", delta["SEC"])
	}
	if baseline.EnvelopeMin() != 1 {
		t.Fatalf("baseline EnvelopeMin: got %d want 1", baseline.EnvelopeMin())
	}
}

func TestDiamondScorecard_LoadWriteFileRoundTrip(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "scorecard.json")
	sc := &DiamondScorecard{
		CEFVersion:      CEFVersion020,
		AssessedAt:      "2026-12-18T04:00:00Z",
		RepoFingerprint: "deadbeef",
		Integrator:      "role:integrator",
		Notes:           "file roundtrip",
		Axes: map[string]AxisGrade{
			"RDB": {Grade: 3, Confidence: 0.8, Drivers: []string{"F-ARCH-005"}},
			"MNT": {Grade: 3, Confidence: 0.8, Drivers: []string{"F-ARCH-001"}},
			"TST": {Grade: 3, Confidence: 0.8, Drivers: []string{"F-TST-004"}},
			"REL": {Grade: 4, Confidence: 0.8, Drivers: []string{"F-CONC-001"}},
			"OBS": {Grade: 4, Confidence: 0.8, Drivers: []string{"F-OBS-001"}},
			"RCV": {Grade: 3, Confidence: 0.8, Drivers: []string{"F-REL-006"}},
			"SEC": {Grade: 4, Confidence: 0.8, Drivers: []string{"F-SEC-001"}},
			"ROB": {Grade: 3, Confidence: 0.8, Drivers: []string{"F-CONC-011"}},
		},
	}
	if err := WriteDiamondScorecardFile(path, sc); err != nil {
		t.Fatalf("WriteDiamondScorecardFile: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("scorecard file missing: %v", err)
	}
	loaded, err := LoadDiamondScorecardFile(path)
	if err != nil {
		t.Fatalf("LoadDiamondScorecardFile: %v", err)
	}
	if loaded.EnvelopeMin() != 3 {
		t.Fatalf("EnvelopeMin: got %d want 3", loaded.EnvelopeMin())
	}
}
