package gantt

import (
	"os/exec"
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func hasRsvgConvertOnPath() bool {
	_, err := exec.LookPath("rsvg-convert")
	return err == nil
}

func assertRsvgExport(t *testing.T, outName, label string, exportFn func(svgPath, outPath string) error) {
	t.Helper()
	if !hasRsvgConvertOnPath() {
		t.Skip("rsvg-convert not on PATH")
	}
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "in.svg")
	outPath := filepath.Join(dir, outName)
	if err := WriteMinimalInteractionSVGFile(svgPath); err != nil {
		t.Fatal(err)
	}
	if err := exportFn(svgPath, outPath); err != nil {
		t.Fatalf("%s failed: %v", label, err)
	}
	st, err := fileutil.Stat(outPath)
	if err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty %s output, err=%v", label, err)
	}
}

func TestExportPNGWithRsvgConvert(t *testing.T) {
	t.Parallel()
	assertRsvgExport(t, "out.png", "ExportPNGWithRsvgConvert", ExportPNGWithRsvgConvert)
}

func TestExportPDFWithRsvgConvert(t *testing.T) {
	t.Parallel()
	assertRsvgExport(t, "out.pdf", "ExportPDFWithRsvgConvert", ExportPDFWithRsvgConvert)
}
