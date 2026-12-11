package matrix

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestMatrixValidate_EmptyRegistryMatchesReportWarning(t *testing.T) {
	dir := t.TempDir()
	regPath := filepath.Join(dir, "matrix_registry.yaml")
	if err := fileutil.WriteSecureFile(regPath, []byte("schema_version: 1\nmatrices: {}\n")); err != nil {
		t.Fatalf("write empty registry: %v", err)
	}

	t.Chdir(dir)
	cmd := NewMatrixValidateCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &outBuf))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{"--registry", regPath, "-f", "json"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected empty registry validate to warn consistently with report (exit 0), got error: %v", err)
	}
	if !strings.Contains(errBuf.String(), "Warning:") {
		t.Errorf("expected warning on stderr for empty registry, got: %q", errBuf.String())
	}
	if !strings.Contains(outBuf.String(), `"entries": []`) {
		t.Errorf("expected empty entries array in JSON output, got: %q", outBuf.String())
	}
}
