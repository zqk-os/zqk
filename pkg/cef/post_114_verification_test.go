package cef

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Static Floor: loads the published post-114/114 CEF v0.2.0 scorecard, verifies
// schema compliance, grade 4 across all 8 core + 3 optional axes, and exact
// per-axis deltas vs the prior post-hardening scorecard.
func TestPost114Scorecard_LoadAndSchemaCompliance(t *testing.T) {
	t.Parallel()

	post114Path := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_114_SCORECARD.json")
	priorPath := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_HARDENING_SCORECARD.json")

	sc, err := LoadDiamondScorecardFile(post114Path)
	if err != nil {
		t.Fatalf("LoadDiamondScorecardFile(%s): %v", post114Path, err)
	}
	if sc.CEFVersion != CEFVersion020 {
		t.Fatalf("cef_version: got %q want %q", sc.CEFVersion, CEFVersion020)
	}
	if got := sc.EnvelopeMin(); got != 4 {
		t.Fatalf("EnvelopeMin: got %d want 4", got)
	}
	for _, axis := range CoreAxes {
		grade, ok := sc.Axes[axis]
		if !ok {
			t.Fatalf("missing core axis %s", axis)
		}
		if grade.Grade != 4 {
			t.Fatalf("core axis %s grade: got %d want 4", axis, grade.Grade)
		}
	}
	for _, opt := range []string{"CMP", "OPS", "MOD"} {
		grade, ok := sc.OptionalAxes[opt]
		if !ok {
			t.Fatalf("missing optional axis %s", opt)
		}
		if grade.Grade != 4 {
			t.Fatalf("optional axis %s grade: got %d want 4", opt, grade.Grade)
		}
	}

	prior, err := LoadDiamondScorecardFile(priorPath)
	if err != nil {
		t.Fatalf("LoadDiamondScorecardFile(%s): %v", priorPath, err)
	}
	deltas, err := CompareDiamondScorecards(prior, sc)
	if err != nil {
		t.Fatalf("CompareDiamondScorecards: %v", err)
	}
	wantDeltas := map[string]int{
		"RDB": 1,
		"MNT": 1,
		"TST": 1,
		"REL": 0,
		"OBS": 0,
		"RCV": 1,
		"SEC": 0,
		"ROB": 1,
	}
	for axis, want := range wantDeltas {
		if got := deltas[axis]; got != want {
			t.Fatalf("delta[%s]: got %d want %d", axis, got, want)
		}
	}
}

// Operational Dynamic Proof: validates live post-114 scorecard against prior scorecard
// and live follow-up inventory, confirming 114 Applied / 0 Still open / 0 Deferred
// and zero test hygiene regressions in pkg/cef.
func TestPost114Inventory_All114AppliedAndZeroDrift(t *testing.T) {
	t.Parallel()

	post114Path := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_114_SCORECARD.json")
	priorPath := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_HARDENING_SCORECARD.json")
	inventoryPath := filepath.Join("..", "..", "docs", "quality", "cef-follow-up-v0.15.md")

	if err := ValidatePost114Scorecard(post114Path, priorPath, inventoryPath); err != nil {
		t.Fatalf("ValidatePost114Scorecard failed: %v", err)
	}

	raw, err := fileutil.ReadFile(inventoryPath)
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	summary, err := ParseFollowUpInventory(raw)
	if err != nil {
		t.Fatalf("ParseFollowUpInventory: %v", err)
	}
	if summary.Applied != 114 || summary.StillOpen != 0 || summary.IntentionallyDeferred != 0 || summary.Total != 114 {
		t.Fatalf("unexpected tally: %+v", summary)
	}

	violations, err := CheckTestHygieneGuards(".")
	if err != nil {
		t.Fatalf("CheckTestHygieneGuards(pkg/cef): %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("pkg/cef has test hygiene violations: %v", violations)
	}
}

// Negative Adversarial Boundary: verifies ParseFollowUpInventory and ValidatePost114Scorecard
// fail closed on Still open rows, tampered summaries, unknown dispositions, and regressed axes.
func TestPost114Inventory_RejectsStillOpenOrTamperedSummary(t *testing.T) {
	t.Parallel()

	t.Run("rejects_still_open_finding", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		content := strings.Join([]string{
			"# CEF follow-up inventory",
			"## Summary",
			"| Disposition | Count |",
			"| --- | ---: |",
			"| Applied | 1 |",
			"| Still open | 1 |",
			"| Intentionally deferred | 0 |",
			"| Total | 2 |",
			"## Inventory",
			"| ID | Recommendation | Disposition | Evidence |",
			"| --- | --- | --- | --- |",
			"| F-ARCH-001 | Clean up | Applied | Done |",
			"| F-TST-008 | Remove skips | Still open | Pending |",
		}, "\n")
		p := filepath.Join(dir, "open.md")
		if err := fileutil.WriteSecureFile(p, []byte(content)); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		raw, err := fileutil.ReadFile(p)
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		if _, err := ParseFollowUpInventory(raw); err == nil {
			t.Fatal("expected ParseFollowUpInventory to reject Still open row")
		}
	})

	t.Run("rejects_tampered_summary_counts", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		content := strings.Join([]string{
			"# CEF follow-up inventory",
			"## Summary",
			"| Disposition | Count |",
			"| --- | ---: |",
			"| Applied | 114 |",
			"| Still open | 0 |",
			"| Intentionally deferred | 0 |",
			"| Total | 114 |",
			"## Inventory",
			"| ID | Recommendation | Disposition | Evidence |",
			"| --- | --- | --- | --- |",
			"| F-ARCH-001 | Clean up | Applied | Done |",
		}, "\n")
		p := filepath.Join(dir, "tampered.md")
		if err := fileutil.WriteSecureFile(p, []byte(content)); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		raw, err := fileutil.ReadFile(p)
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		if _, err := ParseFollowUpInventory(raw); err == nil {
			t.Fatal("expected ParseFollowUpInventory to reject mismatched summary")
		}
	})

	t.Run("rejects_unknown_disposition_and_duplicate_id", func(t *testing.T) {
		t.Parallel()
		unknown := strings.Join([]string{
			"## Summary",
			"| Applied | 1 |",
			"| Still open | 0 |",
			"| Intentionally deferred | 0 |",
			"| Total | 1 |",
			"## Inventory",
			"| F-SEC-001 | Auth | Waived | None |",
		}, "\n")
		if _, err := ParseFollowUpInventory([]byte(unknown)); err == nil {
			t.Fatal("expected unknown disposition error")
		}

		dup := strings.Join([]string{
			"## Summary",
			"| Applied | 2 |",
			"| Still open | 0 |",
			"| Intentionally deferred | 0 |",
			"| Total | 2 |",
			"## Inventory",
			"| F-SEC-001 | Auth | Applied | Done |",
			"| F-SEC-001 | Auth | Applied | Done |",
		}, "\n")
		if _, err := ParseFollowUpInventory([]byte(dup)); err == nil {
			t.Fatal("expected duplicate finding ID error")
		}
	})

	t.Run("rejects_regressed_axis_or_sub4_envelope", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		priorPath := filepath.Join("..", "..", "docs", "quality", "CEF_V0_2_0_POST_HARDENING_SCORECARD.json")
		inventoryPath := filepath.Join("..", "..", "docs", "quality", "cef-follow-up-v0.15.md")

		regressed := &DiamondScorecard{
			CEFVersion: CEFVersion020,
			AssessedAt: "2026-12-23T16:00:00Z",
			Axes: map[string]AxisGrade{
				"RDB": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-ARCH-005"}},
				"MNT": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-ARCH-001"}},
				"TST": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-TST-008"}},
				"REL": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-CONC-003"}},
				"OBS": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-OBS-003"}},
				"RCV": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-REL-007"}},
				"SEC": {Grade: 3, Confidence: 0.9, Drivers: []string{"F-SEC-002"}}, // regressed from 4 -> 3
				"ROB": {Grade: 4, Confidence: 0.9, Drivers: []string{"F-CQ-003"}},
			},
		}
		badPath := filepath.Join(dir, "regressed.json")
		if err := WriteDiamondScorecardFile(badPath, regressed); err != nil {
			t.Fatalf("write regressed scorecard: %v", err)
		}
		if err := ValidatePost114Scorecard(badPath, priorPath, inventoryPath); err == nil {
			t.Fatal("expected ValidatePost114Scorecard to reject regressed SEC axis")
		}
	})
}

// Negative Adversarial Boundary: verifies CheckTestHygieneGuards rejects synthetic
// unapproved error-conditioned t.Skip and bare time.Sleep calls while accepting
// clean fixtures with capability gates and explicitly justified sleeps.
func TestPost114HygieneGuards_RejectsSyntheticSkipAndSleep(t *testing.T) {
	t.Parallel()

	t.Run("rejects_synthetic_error_skip_and_bare_sleep", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		badSrc := `package synthetic

import (
	"errors"
	"testing"
	"time"
)

func TestSyntheticRegressions(t *testing.T) {
	err := errors.New("boom")
	if err != nil {
		t.Skip(err)
	}
	time.Sleep(10 * time.Millisecond)
}
`
		badFile := filepath.Join(dir, "regression_fixture_test.go")
		if err := fileutil.WriteSecureFile(badFile, []byte(badSrc)); err != nil {
			t.Fatalf("write bad fixture: %v", err)
		}

		violations, err := CheckTestHygieneGuards(dir)
		if err != nil {
			t.Fatalf("CheckTestHygieneGuards: %v", err)
		}
		if len(violations) != 2 {
			t.Fatalf("expected 2 violations (skip + sleep), got %d: %v", len(violations), violations)
		}
		joined := strings.Join(violations, "\n")
		if !strings.Contains(joined, "error-conditioned t.Skip") {
			t.Fatalf("expected error-conditioned t.Skip violation, got:\n%s", joined)
		}
		if !strings.Contains(joined, "unapproved time.Sleep") {
			t.Fatalf("expected unapproved time.Sleep violation, got:\n%s", joined)
		}
	})

	t.Run("accepts_clean_fixture_and_justified_sleep", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cleanSrc := `package synthetic

import (
	"testing"
	"time"
)

func TestCleanFixture(t *testing.T) {
	if testing.Short() {
		t.Skip("skip slow test in short mode")
	}
	// cef:allow-sleep: intentional timing probe in synthetic fixture
	time.Sleep(time.Millisecond)
}
`
		cleanFile := filepath.Join(dir, "clean_fixture_test.go")
		if err := fileutil.WriteSecureFile(cleanFile, []byte(cleanSrc)); err != nil {
			t.Fatalf("write clean fixture: %v", err)
		}

		violations, err := CheckTestHygieneGuards(dir)
		if err != nil {
			t.Fatalf("CheckTestHygieneGuards: %v", err)
		}
		if len(violations) != 0 {
			t.Fatalf("expected 0 violations on clean fixture, got %d: %v", len(violations), violations)
		}
	})
}
