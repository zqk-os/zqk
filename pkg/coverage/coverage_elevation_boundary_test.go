package coverage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingProfileReader struct {
	err error
}

func (f failingProfileReader) Read([]byte) (int, error) {
	return 0, f.err
}

func TestProfileBlockValidateAndParseLineBoundaries(t *testing.T) {
	emptyPath := &ProfileBlock{
		Path:      "   ",
		StartLine: 1,
		StartCol:  1,
		EndLine:   2,
		EndCol:    1,
		NumStmt:   1,
		Count:     1,
	}
	if err := emptyPath.Validate(false); !errors.Is(err, ErrInvalidProfilePath) {
		t.Fatalf("expected ErrInvalidProfilePath for blank path, got %v", err)
	}

	m := NewMerger()
	for _, skipLine := range []string{"", "   \t ", "mode: atomic"} {
		blk, err := m.ParseLine(skipLine)
		if err != nil || blk != nil {
			t.Fatalf("expected (nil, nil) for %q, got (%+v, %v)", skipLine, blk, err)
		}
	}

	badLines := []string{
		"only_two fields",
		"pkg/a/a.go:1,2.1 1 1",
		"pkg/a/a.go:1.1,2 1 1",
		"pkg/a/a.go:1.1.1,2.1 1 1",
	}
	for _, line := range badLines {
		if _, err := m.ParseLine(line); !errors.Is(err, ErrMalformedCoverageLine) {
			t.Fatalf("expected ErrMalformedCoverageLine for %q, got %v", line, err)
		}
	}
}

func TestParseProfile_BlankLinesInvalidModesAndScanError(t *testing.T) {
	m := NewMerger()

	withBlanks := "\n  \nmode: atomic\n\n  \npkg/a/a.go:1.1,2.1 2 3\n\n"
	mode, blocks, err := m.ParseProfile(strings.NewReader(withBlanks))
	if err != nil {
		t.Fatalf("ParseProfile with blanks failed: %v", err)
	}
	if mode != ModeAtomic || len(blocks) != 1 {
		t.Fatalf("unexpected result: mode=%q len=%d", mode, len(blocks))
	}

	invalidModes := []string{
		"mode:\n",
		"mode: atomic extra\n",
		"mode: bogus\n",
	}
	for _, payload := range invalidModes {
		if _, _, err := m.ParseProfile(strings.NewReader(payload)); !errors.Is(err, ErrInvalidCoverageMode) {
			t.Fatalf("expected ErrInvalidCoverageMode for %q, got %v", payload, err)
		}
	}

	if _, _, err := m.ParseProfile(strings.NewReader("mode: atomic\nmalformed_line\n")); !errors.Is(err, ErrMalformedCoverageLine) {
		t.Fatalf("expected ErrMalformedCoverageLine on bad profile line, got %v", err)
	}

	boom := errors.New("reader exploded")
	if _, _, err := m.ParseProfile(failingProfileReader{err: boom}); !errors.Is(err, boom) {
		t.Fatalf("expected wrapped reader error, got %v", err)
	}
}

func TestRollupMergeShardsAndMergeFiles_FailClosedErrors(t *testing.T) {
	// Rollup fails closed when merged profile has zero blocks (empty profile error from rollup parser).
	emptyMerged := NewMergedProfile(ModeAtomic)
	if _, err := emptyMerged.Rollup(80.0); err == nil || !strings.Contains(err.Error(), "failed to synthesize rollup") {
		t.Fatalf("expected Rollup error for empty profile, got %v", err)
	}

	// MergeShards surfaces parse errors with shard index context.
	m := NewMerger()
	if _, err := m.MergeShards([]byte("mode: bogus\npkg/a.go:1.1,2.1 1 1\n")); err == nil || !strings.Contains(err.Error(), "shard 0:") {
		t.Fatalf("expected shard 0 error, got %v", err)
	}

	// MergeFiles fails closed when target path is a directory (ReadFile IO error, root-safe across darwin/linux).
	dirAsFile := filepath.Join(t.TempDir(), "shard-dir.out")
	if err := fileutil.EnsureDir(dirAsFile); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if _, err := m.MergeFiles(dirAsFile); err == nil || !strings.Contains(err.Error(), "coverage: read") {
		t.Fatalf("expected read error for directory shard path, got %v", err)
	}
}
