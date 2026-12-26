package quality

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func seedMatrixFiles(t *testing.T, csvBody, profBody string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	csvPath := filepath.Join(dir, "matrix.csv")
	profPath := filepath.Join(dir, "profile.yaml")
	if err := fileutil.WriteFile(csvPath, []byte(csvBody), paths.FilePerm600); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	if err := fileutil.WriteFile(profPath, []byte(profBody), paths.FilePerm600); err != nil {
		t.Fatalf("write profile: %v", err)
	}
	return csvPath, profPath
}

func seedSyntheticCEFSource(t *testing.T, injectStub bool) string {
	t.Helper()
	srcDir := t.TempDir()
	for i, def := range CEFPromptRegistry {
		full := filepath.Join(srcDir, filepath.FromSlash(def.RelPath))
		if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm750); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		body := "# " + def.Title + "\nEvaluates " + def.Lens + ".\n"
		if injectStub && i == 0 {
			body += "UNGRADED\n"
		}
		if err := fileutil.WriteFile(full, []byte(body), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	return srcDir
}

func TestBuildSentinelPipeline_FFmpegHermeticAndNilAnalyzer(t *testing.T) {
	binDir := t.TempDir()
	ffmpegPath := filepath.Join(binDir, "ffmpeg")
	script := "#!/bin/sh\n" +
		"last=\"\"\n" +
		"for a in \"$@\"; do last=\"$a\"; done\n" +
		"case \"$*\" in\n" +
		"  *fail.mp4*) exit 1 ;;\n" +
		"  *empty.mp4*) exit 0 ;;\n" +
		"  *) dir=$(dirname \"$last\"); printf 'img1' > \"$dir/frame_1.jpg\"; exit 0 ;;\n" +
		"esac\n"
	if err := fileutil.WriteFile(ffmpegPath, []byte(script), paths.DirPerm755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("PATH", binDir+string(filepath.ListSeparator)+"/bin:/usr/bin")

	pipe := BuildSentinelPipeline(nil, &mockAnalyzer{
		result: llm.AnalysisResult{Summary: "clear scene", TruthScore: 0.95},
	})
	ctx := &pipeline.Context{Ctx: context.Background()}

	resAny, err := pipe.Run(ctx, &SentinelPayload{VideoURL: "ok.mp4", Script: "clear scene"})
	if err != nil {
		t.Fatalf("expected fake ffmpeg extraction to succeed: %v", err)
	}
	res, ok := resAny.(*SentinelPayload)
	if !ok || !res.Approved || len(res.Frames) != 1 {
		t.Fatalf("unexpected approved sentinel payload: %+v", resAny)
	}

	if _, err := pipe.Run(ctx, &SentinelPayload{VideoURL: "empty.mp4"}); err == nil {
		t.Fatal("expected error when ffmpeg extracts zero frames")
	}
	if _, err := pipe.Run(ctx, &SentinelPayload{VideoURL: "fail.mp4"}); err == nil {
		t.Fatal("expected error when ffmpeg exits non-zero")
	}

	nilPipe := BuildSentinelPipeline(nil, nil)
	if _, err := nilPipe.Run(ctx, &SentinelPayload{Frames: [][]byte{[]byte("f1")}}); err == nil {
		t.Fatal("expected error when multimodal analyzer is nil")
	}
}

func TestBuildCanonicalCEFPack_AutoKeyAndFailureBoundaries(t *testing.T) {
	t.Parallel()
	goodSrc := seedSyntheticCEFSource(t, false)
	destDir := filepath.Join(t.TempDir(), "pack")
	manifest, err := BuildCanonicalCEFPack(goodSrc, destDir, nil)
	if err != nil || manifest == nil || manifest.Name != "code-eval" {
		t.Fatalf("BuildCanonicalCEFPack with auto key failed: manifest=%+v err=%v", manifest, err)
	}

	stubSrc := seedSyntheticCEFSource(t, true)
	if _, err := BuildCanonicalCEFPack(stubSrc, filepath.Join(t.TempDir(), "stub-pack"), nil); err == nil {
		t.Fatal("expected stub rejection error")
	}

	blocker := filepath.Join(t.TempDir(), "file-blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := BuildCanonicalCEFPack(goodSrc, filepath.Join(blocker, "nested"), nil); err == nil {
		t.Fatal("expected error when destPackDir parent is a regular file")
	}
	if _, err := ConvertCEFPrompts(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("expected error for missing CEF source directory")
	}
}

func TestUpdateMatrixCSVByFilter_BoundariesAndErrors(t *testing.T) {
	t.Parallel()
	csvBody := "file_path,owner,gate1,cvs_id\npkg/a.go,alice,no,CVS-1\npkg/b.go,alice,no,CVS-2\npkg/c.go,bob,,\n"
	profBody := "completion:\n  done_values:\n    - yes\n  gate_columns:\n    - gate1\n"
	csvPath, profPath := seedMatrixFiles(t, csvBody, profBody)

	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", nil, []string{"gate1=yes"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for empty filters")
	}
	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "alice"}, nil, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for empty setPairs")
	}
	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "alice"}, []string{"badpair"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for malformed setPair")
	}
	if _, err := UpdateMatrixCSVByFilter(filepath.Join(t.TempDir(), "missing.csv"), profPath, "m", map[string]string{"owner": "alice"}, []string{"gate1=yes"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for missing csv")
	}
	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"unknown": "x"}, []string{"gate1=yes"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for unknown filter column")
	}
	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "alice"}, []string{"unknown=yes"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error for unknown set column")
	}
	if _, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "nobody"}, []string{"gate1=yes"}, nil, 0, true, nil, ""); err == nil {
		t.Fatal("expected error when no rows match filter")
	}

	res, err := UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "alice"}, []string{"gate1=done"}, map[string]string{"done": "yes"}, 1, true, nil, "cvs_id")
	if err != nil || res.UpdatedCount != 1 || res.Wrote || len(res.CvsIDs) != 1 {
		t.Fatalf("unexpected dry-run bulk update result: res=%+v err=%v", res, err)
	}

	blocker := filepath.Join(t.TempDir(), "backup-blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write backup blocker: %v", err)
	}
	_, err = UpdateMatrixCSVByFilter(csvPath, profPath, "m", map[string]string{"owner": "alice"}, []string{"gate1=yes"}, nil, 1, false, &MatrixWriteOpts{BackupPath: filepath.Join(blocker, "backup.csv")}, "")
	if err == nil {
		t.Fatal("expected backup dir creation error")
	}
}

func TestUpdateMatrixCSVRow_AndCSVReaderBoundaries(t *testing.T) {
	t.Parallel()
	var nilReader *matrixCSVReader
	if nilReader.hasCol("id") {
		t.Fatal("nil matrixCSVReader.hasCol must be false")
	}

	csvBody := "file_path,owner,gate1\npkg/a.go,alice,no\npkg/short.go,bob,\n"
	profBody := "completion:\n  done_values:\n    - yes\n  gate_columns:\n    - gate1\n"
	csvPath, profPath := seedMatrixFiles(t, csvBody, profBody)

	if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m", "", "pkg/a.go", []string{"gate1=yes"}, nil, true, nil); err == nil {
		t.Fatal("expected blank matchColumn error")
	}
	if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m", "file_path", "", []string{"gate1=yes"}, nil, true, nil); err == nil {
		t.Fatal("expected blank matchValue error")
	}
	if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m", "missing_col", "x", []string{"gate1=yes"}, nil, true, nil); err == nil {
		t.Fatal("expected missing match column error")
	}
	if _, err := UpdateMatrixCSVRow(csvPath, profPath, "m", "file_path", "pkg/missing.go", []string{"gate1=yes"}, nil, true, nil); err == nil {
		t.Fatal("expected no matching row error")
	}

	res, err := UpdateMatrixCSVRow(csvPath, profPath, "m", "file_path", "./pkg/short.go", []string{"gate1=yes"}, nil, false, nil)
	if err != nil || !res.Wrote || res.RowAfter["gate1"] != "yes" {
		t.Fatalf("expected short row path-normalized update to succeed: res=%+v err=%v", res, err)
	}

	if err := writeCSVAtomic(filepath.Join(t.TempDir(), "no-such-dir", "out.csv"), []string{"a"}, nil); err == nil {
		t.Fatal("expected writeCSVAtomic error for missing directory")
	}
}

func TestQueryMatrixCSV_AndFormattingBoundaries(t *testing.T) {
	t.Parallel()
	if _, err := FormatMatrixGetResultCSV(nil); err == nil {
		t.Fatal("expected error for nil MatrixGetResult")
	}
	formatted, err := FormatMatrixGetResultCSV(&MatrixGetResult{
		Header: []string{"id", "status"},
		Rows:   []map[string]string{{"id": "1", "status": "yes"}},
	})
	if err != nil || !strings.Contains(string(formatted), "1,yes") {
		t.Fatalf("unexpected formatted csv: %q err=%v", string(formatted), err)
	}

	noFilePathCSV, profPath := seedMatrixFiles(t, "id,status\n1,yes\n", "completion:\n  done_values:\n    - yes\n")
	if _, err := QueryMatrixCSV(noFilePathCSV, profPath, "m", nil, "", true, "", "", 0, nil); err == nil {
		t.Fatal("expected error for --go-only without file_path column")
	}
	if _, err := QueryMatrixCSV(noFilePathCSV, profPath, "m", nil, "*.go", false, "", "", 0, nil); err == nil {
		t.Fatal("expected error for --glob without file_path column")
	}
	if _, err := QueryMatrixCSV(noFilePathCSV, profPath, "m", nil, "", false, "CVS-1", "", 0, nil); err == nil {
		t.Fatal("expected error for --cvs-id without sessionRefCol")
	}
	if _, err := QueryMatrixCSV(noFilePathCSV, profPath, "m", nil, "", false, "CVS-1", "missing_ref", 0, nil); err == nil {
		t.Fatal("expected error for missing sessionRefCol")
	}

	richCSV, _ := seedMatrixFiles(t, "file_path,status,cvs_id\npkg/a.go,yes,CVS-1\npkg/b.txt,yes,CVS-1\npkg/c.go,no,CVS-2\npkg/d.go,yes,\n", "completion:\n  done_values:\n    - yes\n")
	got, err := QueryMatrixCSV(richCSV, profPath, "m", map[string]string{"status": "yes"}, "pkg/*.go", true, "CVS-1", "cvs_id", 1, []string{"file_path"})
	if err != nil || got.RowCount != 1 || got.Rows[0]["file_path"] != "pkg/a.go" {
		t.Fatalf("unexpected rich QueryMatrixCSV result: got=%+v err=%v", got, err)
	}
	if _, err := QueryMatrixCSV(richCSV, profPath, "m", map[string]string{"missing": "v"}, "", false, "", "", 0, nil); err != nil {
		t.Fatalf("missing filter column should return zero rows cleanly, got err=%v", err)
	}
	malformedCSV, _ := seedMatrixFiles(t, "file_path,status\npkg/a.go\n", "completion:\n  done_values:\n    - yes\n")
	if _, err := QueryMatrixCSV(malformedCSV, profPath, "m", nil, "", false, "", "", 0, nil); err == nil {
		t.Fatal("expected malformed csv wrong-number-of-fields error")
	}

	badProf := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badProf, []byte(":::[\tbad"), paths.FilePerm600); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, _, err := LoadMatrixProfileYAML(badProf); err == nil {
		t.Fatal("expected malformed profile yaml error")
	}
	if gotSummary := summarizeUpdateKeys(nil); gotSummary != "(none)" {
		t.Fatalf("summarizeUpdateKeys(nil) = %q", gotSummary)
	}
	if norm := normalizeValueMapKeys(map[string]string{"  ": "skip", "Done": "yes"}); norm["done"] != "yes" || len(norm) != 1 {
		t.Fatalf("unexpected normalizeValueMapKeys: %+v", norm)
	}
}
