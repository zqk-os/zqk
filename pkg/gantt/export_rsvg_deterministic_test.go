package gantt

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func installFakeRsvgConvert(t *testing.T, scriptBody string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "rsvg-convert")
	if err := fileutil.WriteFile(binPath, []byte(scriptBody), paths.DirPerm755); err != nil {
		t.Fatalf("write fake rsvg-convert: %v", err)
	}
	return binDir
}

func TestExportWithRsvgConvert_DeterministicSuccessAndErrorPaths(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "in.svg")
	if err := WriteMinimalInteractionSVGFile(svgPath); err != nil {
		t.Fatalf("WriteMinimalInteractionSVGFile: %v", err)
	}

	t.Run("missing binary in PATH returns error", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if err := ExportPNGWithRsvgConvert(svgPath, filepath.Join(dir, "missing.png")); err == nil || !strings.Contains(err.Error(), "rsvg-convert not in PATH") {
			t.Fatalf("expected missing binary error for PNG, got %v", err)
		}
		if err := ExportPDFWithRsvgConvert(svgPath, filepath.Join(dir, "missing.pdf")); err == nil || !strings.Contains(err.Error(), "rsvg-convert not in PATH") {
			t.Fatalf("expected missing binary error for PDF, got %v", err)
		}
	})

	t.Run("fake rsvg-convert success for PNG and PDF", func(t *testing.T) {
		script := "#!/bin/sh\n" +
			"out=\"\"\n" +
			"while [ \"$#\" -gt 0 ]; do\n" +
			"  if [ \"$1\" = \"-o\" ]; then shift; out=\"$1\"; fi\n" +
			"  shift\n" +
			"done\n" +
			"printf 'rendered' > \"$out\"\n"
		binDir := installFakeRsvgConvert(t, script)
		t.Setenv("PATH", binDir)

		pngPath := filepath.Join(dir, "ok.png")
		if err := ExportPNGWithRsvgConvert(svgPath, pngPath); err != nil {
			t.Fatalf("ExportPNGWithRsvgConvert failed: %v", err)
		}
		if data, err := fileutil.ReadFile(pngPath); err != nil || string(data) != "rendered" {
			t.Fatalf("unexpected PNG output: %q, err=%v", string(data), err)
		}

		pdfPath := filepath.Join(dir, "ok.pdf")
		if err := ExportPDFWithRsvgConvert(svgPath, pdfPath); err != nil {
			t.Fatalf("ExportPDFWithRsvgConvert failed: %v", err)
		}
		if data, err := fileutil.ReadFile(pdfPath); err != nil || string(data) != "rendered" {
			t.Fatalf("unexpected PDF output: %q, err=%v", string(data), err)
		}
	})

	t.Run("fake rsvg-convert non-zero exit returns wrapped error", func(t *testing.T) {
		script := "#!/bin/sh\necho 'synthetic render failure' >&2\nexit 1\n"
		binDir := installFakeRsvgConvert(t, script)
		t.Setenv("PATH", binDir)

		if err := ExportPNGWithRsvgConvert(svgPath, filepath.Join(dir, "fail.png")); err == nil || !strings.Contains(err.Error(), "synthetic render failure") {
			t.Fatalf("expected PNG render failure, got %v", err)
		}
		if err := ExportPDFWithRsvgConvert(svgPath, filepath.Join(dir, "fail.pdf")); err == nil || !strings.Contains(err.Error(), "synthetic render failure") {
			t.Fatalf("expected PDF render failure, got %v", err)
		}
	})
}
