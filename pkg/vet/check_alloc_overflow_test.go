package vet

import (
	"path/filepath"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCheckAllocSizeOverflow(t *testing.T) {
	tempDir := t.TempDir()

	badSrc := `package sample

func badSliceAdd(a []byte) []byte {
	return make([]byte, len(a)+1)
}

func badMapAdd(m map[string]any) map[string]any {
	return make(map[string]any, len(m)+5)
}

func badSliceMul(n int) []int {
	return make([]int, 0, n*2)
}

func badSliceShift(n uint) []byte {
	return make([]byte, 1<<n)
}
`
	goodSrc := `package sample

import (
	"bytes"
	"maps"
	"slices"
)

func goodBuffer(trimmed []byte) []byte {
	var buf bytes.Buffer
	buf.Write(trimmed)
	buf.WriteByte('\n')
	return buf.Bytes()
}

func goodSliceClone(path []string, next string) []string {
	return append(slices.Clone(path), next)
}

func goodMapClone(src map[string]any) map[string]any {
	dst := maps.Clone(src)
	if dst == nil {
		dst = make(map[string]any)
	}
	return dst
}

func goodKnownLen(src []string) []string {
	return make([]string, 0, len(src))
}

func goodConstExpr() []byte {
	return make([]byte, 0, 64*1024)
}
`

	badFile := filepath.Join(tempDir, "bad.go")
	goodFile := filepath.Join(tempDir, "good.go")

	if err := fileutil.WriteFile(badFile, []byte(badSrc), 0644); err != nil {
		t.Fatalf("write bad file: %v", err)
	}
	if err := fileutil.WriteFile(goodFile, []byte(goodSrc), 0644); err != nil {
		t.Fatalf("write good file: %v", err)
	}

	cfg := DefaultConfig()
	findings, err := CheckAllocSizeOverflow(tempDir, []string{badFile, goodFile}, cfg)
	if err != nil {
		t.Fatalf("CheckAllocSizeOverflow error: %v", err)
	}

	if len(findings) != 4 {
		t.Fatalf("expected 4 findings in bad.go, got %d: %+v", len(findings), findings)
	}

	for _, f := range findings {
		if f.CheckID != checkIDAllocSizeOverflow {
			t.Errorf("unexpected check ID: %s", f.CheckID)
		}
		if f.Severity != SeverityError {
			t.Errorf("expected SeverityError, got %s", f.Severity)
		}
		if filepath.Base(f.File) != "bad.go" {
			t.Errorf("unexpected finding in %s: %s", f.File, f.Message)
		}
	}

	// Verify AllocSizeOverflowExemptions suppresses findings for exempted paths.
	cfg.Hygiene.AllocSizeOverflowExemptions = []string{filepath.ToSlash(badFile)}
	exemptFindings, err := CheckAllocSizeOverflow(tempDir, []string{badFile}, cfg)
	if err != nil {
		t.Fatalf("CheckAllocSizeOverflow exempt error: %v", err)
	}
	if len(exemptFindings) != 0 {
		t.Errorf("expected 0 findings for exempted file, got %d", len(exemptFindings))
	}
}
