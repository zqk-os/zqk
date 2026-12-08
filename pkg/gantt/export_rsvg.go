package gantt

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const defaultRsvgConvertTimeout = 30 * time.Second

func validateRsvgPathArg(role, p string) error {
	if err := strutil.ErrorOnBlank(p, "rsvg-convert %s path cannot be empty", role); err != nil {
		return err
	}
	if strings.HasPrefix(strings.TrimSpace(p), "-") {
		return errfmt.Errorf("rsvg-convert %s path cannot start with '-': %q", role, p)
	}
	return nil
}

func runRsvgConvert(ctx context.Context, svgPath, outPath, format, errPrefix string) error {
	if err := validateRsvgPathArg("input", svgPath); err != nil {
		return err
	}
	if err := validateRsvgPathArg("output", outPath); err != nil {
		return err
	}
	rsvg, err := exec.LookPath("rsvg-convert")
	if err != nil {
		return errfmt.Newf("rsvg-convert not in PATH").Wrap(err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, defaultRsvgConvertTimeout)
	defer cancel()

	var args []string
	if format != "" {
		args = append(args, "-f", format)
	}
	args = append(args, "-o", outPath, "--", svgPath)

	cmd := execwrap.CommandContext(runCtx, rsvg, args...)
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return errfmt.Errorf("%s: %w: %s", errPrefix, runErr, string(out))
	}
	return nil
}

// ExportPNGWithRsvgConvert renders SVG to PNG using the rsvg-convert binary (librsvg).
// Returns an error if the tool is not installed or conversion fails.
func ExportPNGWithRsvgConvert(svgPath, pngPath string) error {
	return ExportPNGWithRsvgConvertContext(context.Background(), svgPath, pngPath)
}

// ExportPNGWithRsvgConvertContext renders SVG to PNG using rsvg-convert with context cancellation and timeout.
func ExportPNGWithRsvgConvertContext(ctx context.Context, svgPath, pngPath string) error {
	return runRsvgConvert(ctx, svgPath, pngPath, "", "rsvg-convert")
}

// ExportPDFWithRsvgConvert renders SVG to PDF using rsvg-convert (-f pdf).
func ExportPDFWithRsvgConvert(svgPath, pdfPath string) error {
	return ExportPDFWithRsvgConvertContext(context.Background(), svgPath, pdfPath)
}

// ExportPDFWithRsvgConvertContext renders SVG to PDF using rsvg-convert (-f pdf) with context cancellation and timeout.
func ExportPDFWithRsvgConvertContext(ctx context.Context, svgPath, pdfPath string) error {
	return runRsvgConvert(ctx, svgPath, pdfPath, "pdf", "rsvg-convert pdf")
}

// WriteMinimalInteractionSVGFile writes MinimalInteractionSVG to path (for export tests/tools).
func WriteMinimalInteractionSVGFile(path string) error {
	return fileutil.WriteSecureFile(path, []byte(MinimalInteractionSVG()))
}
