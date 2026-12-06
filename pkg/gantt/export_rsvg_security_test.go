package gantt

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExportWithRsvgConvert_RejectsFlagInjectionAndEmptyPaths(t *testing.T) {
	t.Parallel()
	if err := ExportPNGWithRsvgConvert("--stylesheet=/etc/passwd", "/tmp/out.png"); err == nil || !strings.Contains(err.Error(), "cannot start with '-'") {
		t.Fatalf("expected flag injection rejection for input path, got %v", err)
	}
	if err := ExportPDFWithRsvgConvert("/tmp/in.svg", "-output.pdf"); err == nil || !strings.Contains(err.Error(), "cannot start with '-'") {
		t.Fatalf("expected flag injection rejection for output path, got %v", err)
	}
	if err := ExportPNGWithRsvgConvert("", "/tmp/out.png"); err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("expected empty input path rejection, got %v", err)
	}
	if err := ExportPDFWithRsvgConvert("/tmp/in.svg", "   "); err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("expected empty output path rejection, got %v", err)
	}
}

func TestExportWithRsvgConvertContext_HonorsTimeout(t *testing.T) {
	binDir := installFakeRsvgConvert(t, "#!/bin/sh\nsleep 5\n")
	t.Setenv("PATH", binDir)
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "in.svg")
	if err := WriteMinimalInteractionSVGFile(svgPath); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if err := ExportPNGWithRsvgConvertContext(ctx, svgPath, filepath.Join(dir, "out.png")); err == nil {
		t.Fatalf("expected timeout error from slow rsvg-convert")
	}
}
