package quality

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/llm"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/pipeline"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubSentinelAnalyzer struct {
	mockAnalyzer
	desc    string
	descErr error
	score   float64
	cmpErr  error
}

func (s *stubSentinelAnalyzer) DescribeScene(_ context.Context, _ [][]byte) (string, error) {
	return s.desc, s.descErr
}

func (s *stubSentinelAnalyzer) SemanticCompare(_ context.Context, _, _ string) (float64, error) {
	return s.score, s.cmpErr
}

func TestParseColumnValuePairs_EdgeCases(t *testing.T) {
	t.Parallel()

	m, err := ParseColumnValuePairs([]string{"", "  ", "status=pass", "owner:qa"}, true, "--set")
	if err != nil || m["status"] != "pass" || m["owner"] != "qa" {
		t.Fatalf("unexpected ParseColumnValuePairs result: %v, err=%v", m, err)
	}
	if _, err := ParseColumnValuePairs([]string{"badpair"}, false, "--filter"); err == nil {
		t.Fatal("expected error for missing separator")
	}
	if _, err := ParseColumnValuePairs([]string{"=val"}, false, "--filter"); err == nil {
		t.Fatal("expected error for empty column name")
	}
	if _, err := ParseColumnValuePairs([]string{"  "}, true, "--set"); err == nil {
		t.Fatal("expected error when requireAtLeastOne=true and no pairs parsed")
	}
}

func TestMatrixValidateResult_AllOKAndFileErrors(t *testing.T) {
	t.Parallel()

	var nilRes *MatrixValidateResult
	if nilRes.AllOK() {
		t.Fatal("nil MatrixValidateResult must not be AllOK")
	}
	if (&MatrixValidateResult{}).AllOK() {
		t.Fatal("empty Entries must not be AllOK")
	}
	if (&MatrixValidateResult{Entries: []MatrixValidateEntry{{Name: "a", OK: true}, {Name: "b", OK: false}}}).AllOK() {
		t.Fatal("failed entry must make AllOK false")
	}
	if !(&MatrixValidateResult{Entries: []MatrixValidateEntry{{Name: "a", OK: true}}}).AllOK() {
		t.Fatal("single OK entry should be AllOK")
	}

	dir := t.TempDir()
	// Directory passed as csvPath -> "path is a directory".
	if _, errs := validateMatrixFiles(dir, filepath.Join(dir, "missing.yaml"), "cvs"); len(errs) == 0 || !strings.Contains(errs[0], "directory") {
		t.Fatalf("expected directory error, got %v", errs)
	}
	// Missing CSV -> error.
	if _, errs := validateMatrixFiles(filepath.Join(dir, "nope.csv"), filepath.Join(dir, "missing.yaml"), "cvs"); len(errs) == 0 {
		t.Fatal("expected missing csv error")
	}
	// Valid CSV missing session_ref_column + invalid profile.
	csvPath := filepath.Join(dir, "m.csv")
	if err := fileutil.WriteFile(csvPath, []byte("id,status\n1,pass\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	rows, errs := validateMatrixFiles(csvPath, filepath.Join(dir, "missing.yaml"), "cvs_ref")
	if rows != 1 || len(errs) < 2 {
		t.Fatalf("expected 1 row and >=2 errors (missing profile + missing session_ref_column), got rows=%d errs=%v", rows, errs)
	}
}

func TestBuildSentinelPipeline_ErrorAndBoundaryPaths(t *testing.T) {
	t.Parallel()

	pctx := pipeline.NewContext(context.Background())

	// Wrong payload type fails at stage 1.
	p1 := BuildSentinelPipeline(nil, &stubSentinelAnalyzer{})
	if _, err := p1.Run(pctx, "not-a-payload"); err == nil {
		t.Fatal("expected error for wrong payload type")
	}

	// Empty VideoURL and no frames fails at extract_frames.
	if _, err := p1.Run(pctx, &SentinelPayload{}); err == nil || !strings.Contains(err.Error(), "video URL is empty") {
		t.Fatalf("expected empty video URL error, got %v", err)
	}

	// DescribeScene error propagates.
	pDescErr := BuildSentinelPipeline(nil, &stubSentinelAnalyzer{descErr: errors.New("vision failed")})
	if _, err := pDescErr.Run(pctx, &SentinelPayload{Frames: [][]byte{{1, 2, 3}}}); err == nil || !strings.Contains(err.Error(), "scene description failed") {
		t.Fatalf("expected scene description error, got %v", err)
	}

	// SemanticCompare error propagates.
	pCmpErr := BuildSentinelPipeline(nil, &stubSentinelAnalyzer{desc: "a cat", cmpErr: errors.New("compare failed")})
	if _, err := pCmpErr.Run(pctx, &SentinelPayload{Frames: [][]byte{{1, 2, 3}}, Script: "a cat"}); err == nil || !strings.Contains(err.Error(), "semantic comparison failed") {
		t.Fatalf("expected semantic comparison error, got %v", err)
	}

	var _ llm.MultimodalAnalyzer = (*stubSentinelAnalyzer)(nil)
}

func TestBuildCanonicalCEFPack_ErrorAndFormatCSVEdgePaths(t *testing.T) {
	t.Parallel()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	// Nonexistent source dir -> ConvertCEFPrompts error.
	if _, err := BuildCanonicalCEFPack(filepath.Join(t.TempDir(), "missing-src"), filepath.Join(t.TempDir(), "dest"), priv); err == nil {
		t.Fatal("expected error for missing cefSourceDir")
	}

	// FormatMatrixGetResultCSV nil & valid result.
	if _, err := FormatMatrixGetResultCSV(nil); err == nil {
		t.Fatal("expected error for nil MatrixGetResult")
	}
	res := &MatrixGetResult{
		Header: []string{"id", "status"},
		Rows:   []map[string]string{{"id": "1", "status": "pass"}},
	}
	out, err := FormatMatrixGetResultCSV(res)
	if err != nil {
		t.Fatalf("FormatMatrixGetResultCSV: %v", err)
	}
	if !strings.Contains(string(out), "id,status") || !strings.Contains(string(out), "1,pass") {
		t.Fatalf("unexpected CSV output: %q", string(out))
	}
}
