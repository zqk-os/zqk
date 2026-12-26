package quality

import (
	"context"
	"crypto/ed25519"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/swarm/metabolism"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCEFPackBuilder_FilesystemAndSealFailureBoundaries(t *testing.T) {
	t.Parallel()

	goodSrc := seedSyntheticCEFSource(t, false)

	t.Run("ConvertCEFPrompts fails when target dir cannot be created", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		blockerFile := filepath.Join(dir, "not-a-dir")
		if err := fileutil.WriteFile(blockerFile, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}
		if _, err := ConvertCEFPrompts(goodSrc, filepath.Join(blockerFile, "templates")); err == nil || !strings.Contains(err.Error(), "failed to create target templates dir") {
			t.Fatalf("expected target dir creation error, got %v", err)
		}
	})

	t.Run("ConvertCEFPrompts fails when destination template path is a directory", func(t *testing.T) {
		t.Parallel()
		targetDir := t.TempDir()
		collidingPath := filepath.Join(targetDir, "preamble.yaml")
		if err := fileutil.MkdirAll(collidingPath, paths.DirPerm750); err != nil {
			t.Fatalf("mkdir colliding template path: %v", err)
		}
		if _, err := ConvertCEFPrompts(goodSrc, targetDir); err == nil || !strings.Contains(err.Error(), "failed to write prompt template") {
			t.Fatalf("expected write prompt template error, got %v", err)
		}
	})

	t.Run("BuildCanonicalCEFPack fails when membranes path is a file", func(t *testing.T) {
		t.Parallel()
		destDir := t.TempDir()
		membranesFile := filepath.Join(destDir, "membranes")
		if err := fileutil.WriteFile(membranesFile, []byte("file"), paths.FilePerm600); err != nil {
			t.Fatalf("write membranes blocker: %v", err)
		}
		if _, err := BuildCanonicalCEFPack(goodSrc, destDir, nil); err == nil || !strings.Contains(err.Error(), "failed to create membranes dir") {
			t.Fatalf("expected membranes dir creation error, got %v", err)
		}
	})

	t.Run("BuildCanonicalCEFPack fails when swarm.yaml path is a directory", func(t *testing.T) {
		t.Parallel()
		destDir := t.TempDir()
		if err := fileutil.MkdirAll(filepath.Join(destDir, "swarm.yaml"), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir swarm.yaml blocker: %v", err)
		}
		if _, err := BuildCanonicalCEFPack(goodSrc, destDir, nil); err == nil || !strings.Contains(err.Error(), "failed to write code-eval swarm.yaml") {
			t.Fatalf("expected swarm.yaml write error, got %v", err)
		}
	})

	t.Run("BuildCanonicalCEFPack fails when sealing with invalid private key length", func(t *testing.T) {
		t.Parallel()
		destDir := filepath.Join(t.TempDir(), "pack-bad-key")
		badKey := ed25519.PrivateKey("too-short")
		if _, err := BuildCanonicalCEFPack(goodSrc, destDir, badKey); err == nil || !strings.Contains(err.Error(), "failed to seal code-eval pack") {
			t.Fatalf("expected seal error with invalid private key, got %v", err)
		}
	})
}

func TestSentinelAndImagePipelines_InvalidPayloadAndTempDirBoundaries(t *testing.T) {
	t.Run("BuildImageVerificationPipeline rejects wrong payload type", func(t *testing.T) {
		pipe := BuildImageVerificationPipeline(nil, &mockAnalyzer{
			result: llm.AnalysisResult{TruthScore: 0.9, Summary: "ok"},
		})
		if _, err := pipe.Run(&pipeline.Context{Ctx: context.Background()}, "wrong-type"); err == nil || !strings.Contains(err.Error(), "expected *ImageVerificationPayload") {
			t.Fatalf("expected wrong payload type error, got %v", err)
		}
	})

	t.Run("sentinel stage helpers reject invalid payload types", func(t *testing.T) {
		if _, err := sentinelDecideApprovalStage(nil, "wrong-type"); err == nil || !strings.Contains(err.Error(), "expected *SentinelPayload") {
			t.Fatalf("expected sentinelDecideApprovalStage type error, got %v", err)
		}
		if _, err := withSentinelAnalyzerPayload((*SentinelPayload)(nil), &mockAnalyzer{}, func(p *SentinelPayload) (any, error) {
			return p, nil
		}); err == nil || !strings.Contains(err.Error(), "sentinel payload is nil") {
			t.Fatalf("expected nil sentinel payload error, got %v", err)
		}
	})

	t.Run("sentinelExtractFramesStage surfaces MkdirTemp failure", func(t *testing.T) {
		dir := t.TempDir()
		blocker := filepath.Join(dir, "tmp-blocker")
		if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write tmp blocker: %v", err)
		}
		t.Setenv("TMPDIR", blocker)
		_, err := sentinelExtractFramesStage(&pipeline.Context{Ctx: context.Background()}, &SentinelPayload{VideoURL: "clip.mp4"})
		if err == nil || !strings.Contains(err.Error(), "failed to create temp dir") {
			t.Fatalf("expected temp dir creation failure, got %v", err)
		}
	})
}

func TestFindingToRemediationBLI_SeverityMappingAndLinterBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		severity string
		wantPrio string
	}{
		{severity: "E2", wantPrio: "p2"},
		{severity: "E3", wantPrio: "p3"},
	}
	for _, tc := range cases {
		bundle, err := FindingToRemediationBLI(metabolism.Finding{
			ID:          "F-ELEV-" + tc.severity,
			Title:       "Harden deterministic validation path",
			Lens:        "L-TESTING",
			Severity:    tc.severity,
			Description: "Validation branch lacked explicit coverage proof",
			Evidence:    "pkg/quality/remediation.go",
			Remediation: "Add targeted boundary tests",
		}, "MS-TEST")
		if err != nil {
			t.Fatalf("severity %s failed: %v", tc.severity, err)
		}
		if got := bundle.BacklogItem[objects.FieldKeyPriority]; got != tc.wantPrio {
			t.Fatalf("severity %s: expected priority %q, got %v", tc.severity, tc.wantPrio, got)
		}
	}

	// Superficial vague phrasing triggers workflow.CheckShovelReadyQuality rejection.
	if _, err := FindingToRemediationBLI(metabolism.Finding{
		ID:          "F-ELEV-VAGUE",
		Title:       "make the code better",
		Lens:        "L-CODE-QUALITY",
		Severity:    "E1",
		Description: "improve the code across modules",
		Remediation: "fix things",
	}, "MS-TEST"); err == nil || !strings.Contains(err.Error(), "failed quality linter") {
		t.Fatalf("expected quality linter failure for superficial finding, got %v", err)
	}
}

func TestBuildMatrixActivityLogEntry_BulkFormatting(t *testing.T) {
	t.Parallel()

	entry := BuildMatrixActivityLogEntry("vetting", "docs/quality/vetting_matrix.csv", true, 4, map[string]string{
		"g_b": "yes",
		"g_a": "yes",
	})
	notes, ok := entry[objects.FieldKeyNotes].(string)
	if !ok {
		t.Fatalf("expected string notes, got %T", entry[objects.FieldKeyNotes])
	}
	if !strings.Contains(notes, "4 row(s)") || !strings.Contains(notes, "g_a, g_b") {
		t.Fatalf("unexpected bulk activity notes: %q", notes)
	}
}

func writeElevationCSV(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

func TestMatrixCSVReaderAndUpdateHelpers_Boundaries(t *testing.T) {
	t.Parallel()

	const validProfile = "completion:\n  gate_columns:\n    - g1\n  done_values:\n    - \"yes\"\n    - \"na\"\n"

	t.Run("openMatrixCSV rejects empty CSV file", func(t *testing.T) {
		t.Parallel()
		csvPath := filepath.Join(t.TempDir(), "empty.csv")
		if err := fileutil.WriteFile(csvPath, []byte(""), paths.FilePerm600); err != nil {
			t.Fatalf("write empty csv: %v", err)
		}
		if _, err := openMatrixCSV(csvPath); err == nil {
			t.Fatal("expected EOF error for empty CSV")
		}
	})

	t.Run("openMatrixForUpdate rejects missing profile", func(t *testing.T) {
		t.Parallel()
		csvPath := writeElevationCSV(t, "matrix.csv", "file_path,g1\na.go,yes\n")
		if _, err := openMatrixForUpdate(csvPath, filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
			t.Fatal("expected error for missing profile")
		}
	})

	t.Run("readAllRows handles parse error and short-row padding", func(t *testing.T) {
		t.Parallel()
		badCSV, profPath := seedMatrixFiles(t, "file_path,g1\n\"unterminated,yes\n", validProfile)
		uBad, err := openMatrixForUpdate(badCSV, profPath)
		if err != nil {
			t.Fatalf("openMatrixForUpdate bad csv: %v", err)
		}
		defer uBad.cr.Close()
		if _, err := uBad.readAllRows(); err == nil {
			t.Fatal("expected parse error for malformed CSV row")
		}

		shortCSV, profPath2 := seedMatrixFiles(t, "file_path,g1,notes\na.go\n", validProfile)
		uShort, err := openMatrixForUpdate(shortCSV, profPath2)
		if err != nil {
			t.Fatalf("openMatrixForUpdate short csv: %v", err)
		}
		defer uShort.cr.Close()
		uShort.cr.reader.FieldsPerRecord = -1
		rows, err := uShort.readAllRows()
		if err != nil {
			t.Fatalf("readAllRows short row failed: %v", err)
		}
		if len(rows) != 1 || len(rows[0]) != 3 || rows[0][1] != "" || rows[0][2] != "" {
			t.Fatalf("expected short row padded to header length 3, got %#v", rows)
		}
	})

	t.Run("commitMatrixCSVUpdate and writeCSVAtomic fail when target is a directory", func(t *testing.T) {
		t.Parallel()
		dirTarget := filepath.Join(t.TempDir(), "matrix_dir")
		if err := fileutil.MkdirAll(dirTarget, paths.DirPerm750); err != nil {
			t.Fatalf("mkdir target dir: %v", err)
		}
		if _, wrote, err := commitMatrixCSVUpdate(dirTarget, nil, []string{"file_path", "g1"}, [][]string{{"a.go", "yes"}}, false); err == nil || wrote {
			t.Fatalf("expected commit failure when csvPath is a directory, wrote=%v err=%v", wrote, err)
		}
	})

	t.Run("applyUpdatesToRow pads short rows and rejects blank gate value", func(t *testing.T) {
		t.Parallel()
		colIdx := map[string]int{"file_path": 0, "g1": 1, "extra": 3}
		gates := map[string]struct{}{"g1": {}}
		doneVals := map[string]struct{}{"yes": {}}

		if _, err := applyUpdatesToRow([]string{"a.go"}, colIdx, 2, map[string]string{"g1": ""}, gates, doneVals); err == nil || !strings.Contains(err.Error(), "invalid value for gate column") {
			t.Fatalf("expected invalid gate value error for empty gate, got %v", err)
		}

		updated, err := applyUpdatesToRow([]string{"a.go"}, colIdx, 2, map[string]string{"g1": "yes", "extra": "ok"}, gates, doneVals)
		if err != nil {
			t.Fatalf("applyUpdatesToRow failed: %v", err)
		}
		if len(updated) != 4 || updated[1] != "yes" || updated[3] != "ok" {
			t.Fatalf("expected expanded row with updated extra col, got %#v", updated)
		}
	})

	t.Run("collectUniqueCvsIDs handles missing col, out-of-range indices, and blank cells", func(t *testing.T) {
		t.Parallel()
		colIdx := map[string]int{"file_path": 0, "session_ref": 1}
		rows := [][]string{
			{"a.go", ""},
			{"b.go", "CVS-2"},
			{"c.go", "CVS-1"},
			{"d.go", "CVS-2"},
		}
		if got := collectUniqueCvsIDs(colIdx, "missing_col", rows, []int{0, 1}); got != nil {
			t.Fatalf("expected nil for missing session column, got %#v", got)
		}
		got := collectUniqueCvsIDs(colIdx, "session_ref", rows, []int{-1, 0, 1, 2, 3, 99})
		if len(got) != 2 || got[0] != "CVS-1" || got[1] != "CVS-2" {
			t.Fatalf("expected sorted unique [CVS-1 CVS-2], got %#v", got)
		}
	})
}

func TestMatrixGet_ProjectionAndQueryBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("projectMatrixColumns skips blank column entries and csvRecordToRow pads short records", func(t *testing.T) {
		t.Parallel()
		res := &MatrixGetResult{
			Header: []string{"file_path", "g1", "notes"},
			Rows:   []map[string]string{{"file_path": "a.go", "g1": "yes", "notes": "ok"}},
		}
		if err := projectMatrixColumns(res, []string{"", "  ", "file_path"}); err != nil {
			t.Fatalf("projectMatrixColumns failed: %v", err)
		}
		if len(res.Header) != 1 || res.Header[0] != "file_path" {
			t.Fatalf("unexpected projected header: %#v", res.Header)
		}

		row := csvRecordToRow([]string{"file_path", "g1", "notes"}, []string{"a.go"})
		if row["file_path"] != "a.go" || row["g1"] != "" || row["notes"] != "" {
			t.Fatalf("expected short record padded with empty strings, got %#v", row)
		}
	})

	t.Run("QueryMatrixCSV handles bad glob and non-matching cvsID", func(t *testing.T) {
		t.Parallel()
		csvBody := "file_path,g1,cvs_id\npkg/a.go,yes,CVS-1\npkg/b.go,yes,CVS-2\n"
		profBody := "completion:\n  gate_columns:\n    - g1\n  done_values:\n    - \"yes\"\n"
		csvPath, profPath := seedMatrixFiles(t, csvBody, profBody)

		resGlob, err := QueryMatrixCSV(csvPath, profPath, "m1", nil, "[invalid-glob", false, "", "", 0, nil)
		if err != nil {
			t.Fatalf("QueryMatrixCSV bad glob returned unexpected error: %v", err)
		}
		if resGlob.RowCount != 0 {
			t.Fatalf("expected 0 matches for malformed glob, got %d", resGlob.RowCount)
		}

		resCvs, err := QueryMatrixCSV(csvPath, profPath, "m1", nil, "", false, "CVS-2", "cvs_id", 0, nil)
		if err != nil {
			t.Fatalf("QueryMatrixCSV cvsID failed: %v", err)
		}
		if resCvs.RowCount != 1 || resCvs.Rows[0]["file_path"] != "pkg/b.go" {
			t.Fatalf("expected only pkg/b.go for CVS-2, got %+v", resCvs.Rows)
		}
	})
}

func TestMatrixReport_ProfileAndSummaryBoundaries(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	noGatesPath := filepath.Join(dir, "no_gates.yaml")
	if err := fileutil.WriteFile(noGatesPath, []byte("completion:\n  done_values:\n    - \"yes\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write no_gates profile: %v", err)
	}
	if _, _, err := LoadMatrixProfileYAML(noGatesPath); err == nil || !strings.Contains(err.Error(), "gate_columns is empty") {
		t.Fatalf("expected empty gate_columns error, got %v", err)
	}

	noDonePath := filepath.Join(dir, "no_done.yaml")
	if err := fileutil.WriteFile(noDonePath, []byte("completion:\n  gate_columns:\n    - g1\n  done_values:\n    - \"\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write no_done profile: %v", err)
	}
	if _, _, err := LoadMatrixProfileYAML(noDonePath); err == nil || !strings.Contains(err.Error(), "done_values is empty") {
		t.Fatalf("expected empty done_values error, got %v", err)
	}

	validProfBody := "completion:\n  gate_columns:\n    - g1\n    - g2\n  done_values:\n    - \"yes\"\n    - \"na\"\n"
	csvBody := strings.Join([]string{
		"file_path,g1,g2",
		"README.md,yes,yes",
		"pkg/a.go,yes,na",
		"pkg/b.go,,custom_state",
		"pkg/c.go,no,pending",
	}, "\n") + "\n"
	csvPath, profPath := seedMatrixFiles(t, csvBody, validProfBody)

	sum, err := SummarizeMatrixFromPaths(csvPath, profPath, true, "cvs_id")
	if err != nil {
		t.Fatalf("SummarizeMatrixFromPaths failed: %v", err)
	}
	if sum.RowTotal != 3 || sum.FullyDoneRows != 1 {
		t.Fatalf("expected 3 go rows with 1 fully done, got total=%d done=%d", sum.RowTotal, sum.FullyDoneRows)
	}
	if sum.PerGate["g1"].Yes != 1 || sum.PerGate["g1"].Pending != 1 || sum.PerGate["g1"].No != 1 {
		t.Fatalf("unexpected g1 counts: %+v", sum.PerGate["g1"])
	}
	if sum.PerGate["g2"].NA != 1 || sum.PerGate["g2"].Other != 1 || sum.PerGate["g2"].Pending != 1 {
		t.Fatalf("unexpected g2 counts: %+v", sum.PerGate["g2"])
	}

	if _, err := SummarizeMatrixFromPaths(filepath.Join(dir, "missing.csv"), profPath, false, ""); err == nil {
		t.Fatal("expected error for missing CSV")
	}

	missingGateCSV := writeElevationCSV(t, "missing_gate.csv", "file_path,g1\npkg/a.go,yes\n")
	if _, err := SummarizeMatrixFromPaths(missingGateCSV, profPath, false, ""); err == nil || !strings.Contains(err.Error(), "missing gate column") {
		t.Fatalf("expected missing gate column error, got %v", err)
	}

	badRowCSV := writeElevationCSV(t, "bad_row.csv", "file_path,g1,g2\n\"unclosed,yes,yes\n")
	if _, err := SummarizeMatrixFromPaths(badRowCSV, profPath, false, ""); err == nil {
		t.Fatal("expected parse error for malformed CSV row")
	}
}

func TestMatrixRegistry_LoadInitAndResolveBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("normalizeValueMapKeys returns nil when all keys are blank", func(t *testing.T) {
		t.Parallel()
		if got := normalizeValueMapKeys(map[string]string{"": "v1", "   ": "v2"}); got != nil {
			t.Fatalf("expected nil for all-blank keys, got %#v", got)
		}
	})

	t.Run("LoadMatrixRegistry handles invalid YAML and nil matrices map", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		badPath := filepath.Join(root, "bad_reg.yaml")
		if err := fileutil.WriteFile(badPath, []byte("matrices: [not-a-map"), paths.FilePerm600); err != nil {
			t.Fatalf("write bad registry: %v", err)
		}
		if _, err := LoadMatrixRegistry(root, badPath); err == nil || !strings.Contains(err.Error(), "matrix registry yaml") {
			t.Fatalf("expected yaml parse error, got %v", err)
		}

		emptyMatricesPath := filepath.Join(root, "empty_matrices.yaml")
		if err := fileutil.WriteFile(emptyMatricesPath, []byte("schema_version: \"2.0.0\"\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write empty matrices registry: %v", err)
		}
		reg, err := LoadMatrixRegistry(root, emptyMatricesPath)
		if err != nil {
			t.Fatalf("LoadMatrixRegistry empty matrices failed: %v", err)
		}
		if reg.Matrices == nil {
			t.Fatal("expected non-nil empty Matrices map")
		}
	})

	t.Run("initDefaultMatrixRegistry tolerates EnsureDir and WriteFileAtomic failures", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		fileBlocker := filepath.Join(dir, "blocker")
		if err := fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		reg1 := initDefaultMatrixRegistry(filepath.Join(fileBlocker, "matrix_registry.yaml"))
		if reg1 == nil || reg1.SchemaVersion != "2.0.0" {
			t.Fatalf("expected default registry struct on EnsureDir failure, got %+v", reg1)
		}

		dirTarget := filepath.Join(dir, "existing_dir")
		if err := fileutil.MkdirAll(dirTarget, paths.DirPerm750); err != nil {
			t.Fatalf("mkdir existing_dir: %v", err)
		}
		reg2 := initDefaultMatrixRegistry(dirTarget)
		if reg2 == nil || reg2.SchemaVersion != "2.0.0" {
			t.Fatalf("expected default registry struct on WriteFileAtomic failure, got %+v", reg2)
		}
	})

	t.Run("MatrixRegistry.Resolve and ResolveMatrixForCLI error boundaries", func(t *testing.T) {
		t.Parallel()
		reg := &MatrixRegistry{
			Matrices: map[string]MatrixRegistryEntry{
				"m1": {CSV: "m1.csv", Profile: "m1.yaml"},
			},
		}
		if _, _, _, err := reg.Resolve("/tmp", ""); !errors.Is(err, ErrNoDefaultMatrix) {
			t.Fatalf("expected ErrNoDefaultMatrix, got %v", err)
		}
		if _, _, _, err := reg.Resolve("/tmp", "unknown_matrix"); err == nil || !strings.Contains(err.Error(), "unknown matrix name") {
			t.Fatalf("expected unknown matrix name error, got %v", err)
		}
		if _, err := ResolveMatrixForCLI(t.TempDir(), "m1", "custom_missing_registry.yaml", "", ""); err == nil {
			t.Fatal("expected error for missing non-default registry")
		}
	})
}

func TestMatrixValidate_RegistryAndFileBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if _, err := ValidateMatrixRegistry(root, "", "missing_custom_registry.yaml"); err == nil {
		t.Fatal("expected error when custom registry file does not exist")
	}

	regBody := "schema_version: \"2.0.0\"\nmatrices:\n  m1:\n    csv: m1.csv\n    profile: m1.yaml\n"
	regPath := filepath.Join(root, "reg.yaml")
	if err := fileutil.WriteFile(regPath, []byte(regBody), paths.FilePerm600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	valUnknown, err := ValidateMatrixRegistry(root, "nonexistent", regPath)
	if err != nil {
		t.Fatalf("ValidateMatrixRegistry unknown name returned unexpected error: %v", err)
	}
	if valUnknown.AllOK() || len(valUnknown.Entries) != 1 || valUnknown.Entries[0].OK {
		t.Fatalf("expected single failed entry for unknown matrix name, got %+v", valUnknown)
	}

	profPath := filepath.Join(root, "m1.yaml")
	if err := fileutil.WriteFile(profPath, []byte("completion:\n  gate_columns:\n    - g1\n  done_values:\n    - \"yes\"\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write profile: %v", err)
	}

	emptyCSV := filepath.Join(root, "empty.csv")
	if err := fileutil.WriteFile(emptyCSV, []byte(""), paths.FilePerm600); err != nil {
		t.Fatalf("write empty csv: %v", err)
	}
	rows, errs := validateMatrixFiles(emptyCSV, profPath, "")
	if rows != 0 || len(errs) == 0 {
		t.Fatalf("expected error for empty CSV, rows=%d errs=%v", rows, errs)
	}

	malformedCSV := filepath.Join(root, "malformed.csv")
	if err := fileutil.WriteFile(malformedCSV, []byte("file_path,g1\n\"unterminated,yes\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write malformed csv: %v", err)
	}
	rows2, errs2 := validateMatrixFiles(malformedCSV, profPath, "")
	if rows2 != 0 || len(errs2) == 0 || !strings.Contains(errs2[0], "csv row 1") {
		t.Fatalf("expected csv row 1 parse error, rows=%d errs=%v", rows2, errs2)
	}
}

func TestMatrixUpdate_BulkSampleCapAndRowErrorBoundaries(t *testing.T) {
	t.Parallel()

	const profBody = "completion:\n  gate_columns:\n    - g1\n  done_values:\n    - \"yes\"\n    - \"na\"\n"

	t.Run("UpdateMatrixCSVByFilter caps RowAfterSamples at 5 and surfaces row errors", func(t *testing.T) {
		t.Parallel()
		csvLines := []string{
			"id,file_path,g1",
			"R1,a1.go,no",
			"R2,a2.go,no",
			"R3,a3.go,no",
			"R4,a4.go,no",
			"R5,a5.go,no",
			"R6,a6.go,no",
		}
		csvPath, profPath := seedMatrixFiles(t, strings.Join(csvLines, "\n")+"\n", profBody)

		res, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m1", map[string]string{"g1": "no"}, []string{"g1=yes"}, nil, 0, true, nil, "")
		if err != nil {
			t.Fatalf("bulk dry-run update failed: %v", err)
		}
		if res.UpdatedCount != 6 || len(res.RowAfterSamples) != maxRowAfterSamples {
			t.Fatalf("expected 6 updated rows and %d samples, got count=%d samples=%d", maxRowAfterSamples, res.UpdatedCount, len(res.RowAfterSamples))
		}

		// Invalid gate value inside bulk update.
		if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m1", map[string]string{"g1": "no"}, []string{"g1=invalid"}, nil, 0, true, nil, ""); err == nil || !strings.Contains(err.Error(), "invalid value for gate column") {
			t.Fatalf("expected invalid gate value error, got %v", err)
		}

		// Malformed CSV row inside bulk update.
		badCSV, badProf := seedMatrixFiles(t, "id,g1\n\"bad,no\n", profBody)
		if _, err := UpdateMatrixCSVByFilter(badCSV, badProf, "m1", map[string]string{"g1": "no"}, []string{"g1=yes"}, nil, 0, true, nil, ""); err == nil {
			t.Fatal("expected parse error for malformed CSV in UpdateMatrixCSVByFilter")
		}
	})

	t.Run("UpdateMatrixCSVRow covers non-file_path matching and error boundaries", func(t *testing.T) {
		t.Parallel()
		csvPath, profPath := seedMatrixFiles(t, "id,g1\nROW-1,no\nROW-2,no\n", profBody)

		// Invalid setPairs syntax.
		if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m1", "id", "ROW-1", []string{"missing_equals"}, nil, true, nil); err == nil {
			t.Fatal("expected setPairs parse error")
		}

		// Missing profile triggers openMatrixForUpdate error.
		if _, err := UpdateMatrixCSVRow(csvPath, filepath.Join(t.TempDir(), "missing.yaml"), "m1", "id", "ROW-1", []string{"g1=yes"}, nil, true, nil); err == nil {
			t.Fatal("expected openMatrixForUpdate error")
		}

		// Unknown update column triggers validateHeaderColumns error.
		if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m1", "id", "ROW-1", []string{"unknown_col=yes"}, nil, true, nil); err == nil || !strings.Contains(err.Error(), "unknown column") {
			t.Fatalf("expected unknown column error, got %v", err)
		}

		// Non-file_path matchColumn success path.
		res, err := UpdateMatrixCSVRow(csvPath, profPath, "m1", "id", "ROW-2", []string{"g1=yes"}, nil, false, nil)
		if err != nil {
			t.Fatalf("UpdateMatrixCSVRow by id failed: %v", err)
		}
		if res.RowIndex != 1 || !res.Wrote || res.RowAfter["g1"] != "yes" {
			t.Fatalf("unexpected row update result: %+v", res)
		}

		// Commit error when BackupPath equals csvPath.
		if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m1", "id", "ROW-1", []string{"g1=yes"}, nil, false, &MatrixWriteOpts{BackupPath: csvPath}); err == nil || !strings.Contains(err.Error(), "backup path must differ") {
			t.Fatalf("expected backup path conflict error, got %v", err)
		}

		// Malformed CSV triggers readAllRows error.
		badCSV, badProf := seedMatrixFiles(t, "id,g1\n\"unterminated,no\n", profBody)
		if _, err := UpdateMatrixCSVRow(badCSV, badProf, "m1", "id", "ROW-1", []string{"g1=yes"}, nil, true, nil); err == nil {
			t.Fatal("expected readAllRows error for malformed CSV")
		}
	})
}
