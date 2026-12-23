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

func TestExportPNGWithRsvgConvert(t *testing.T) {
	t.Parallel()
	if !hasRsvgConvertOnPath() {
		t.Skip("rsvg-convert not on PATH")
	}
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "in.svg")
	pngPath := filepath.Join(dir, "out.png")
	if err := WriteMinimalInteractionSVGFile(svgPath); err != nil {
		t.Fatal(err)
	}
	if err := ExportPNGWithRsvgConvert(svgPath, pngPath); err != nil {
		t.Fatalf("ExportPNGWithRsvgConvert failed: %v", err)
	}
	st, err := fileutil.Stat(pngPath)
	if err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty PNG, err=%v", err)
	}
}

func TestExportPDFWithRsvgConvert(t *testing.T) {
	t.Parallel()
	if !hasRsvgConvertOnPath() {
		t.Skip("rsvg-convert not on PATH")
	}
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "in.svg")
	pdfPath := filepath.Join(dir, "out.pdf")
	if err := WriteMinimalInteractionSVGFile(svgPath); err != nil {
		t.Fatal(err)
	}
	if err := ExportPDFWithRsvgConvert(svgPath, pdfPath); err != nil {
		t.Fatalf("ExportPDFWithRsvgConvert failed: %v", err)
	}
	st, err := fileutil.Stat(pdfPath)
	if err != nil || st.Size() == 0 {
		t.Fatalf("expected non-empty PDF, err=%v", err)
	}
}
