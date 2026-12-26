package media

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/specbuilder"
)

type failingSpecBuilder struct {
	err error
}

func (b *failingSpecBuilder) WithSpec(specbuilder.APISpec) specbuilder.Builder { return b }
func (b *failingSpecBuilder) WithTelemetry(bool) specbuilder.Builder           { return b }
func (b *failingSpecBuilder) WithResiliency(bool) specbuilder.Builder          { return b }
func (b *failingSpecBuilder) Build() (specbuilder.APIClient, error)            { return nil, b.err }

type failingConcatWriter struct {
	writeErr error
	closeErr error
}

func (w *failingConcatWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *failingConcatWriter) Close() error {
	return w.closeErr
}

func TestBuildMediaSpecClient_BuilderErrorPropagates(t *testing.T) {
	origBuilder := mediaNewSpecBuilder
	t.Cleanup(func() {
		mediaNewSpecBuilder = origBuilder
	})

	mediaNewSpecBuilder = func() specbuilder.Builder {
		return &failingSpecBuilder{err: errors.New("builder init failed")}
	}

	client, err := buildMediaSpecClient("fal", "https://example.invalid")
	if err == nil || client != nil {
		t.Fatalf("expected error and nil client, got client=%v err=%v", client, err)
	}
	if !strings.Contains(err.Error(), "failed to build fal API client") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestWriteConcatListFile_AbsWriteCloseFailurePaths(t *testing.T) {
	origAbs := mediaAbsPath
	origCreate := mediaCreateConcatFile
	t.Cleanup(func() {
		mediaAbsPath = origAbs
		mediaCreateConcatFile = origCreate
	})

	mediaAbsPath = func(string) (string, error) {
		return "", errors.New("abs lookup failed")
	}
	mediaCreateConcatFile = func(string) (io.WriteCloser, error) {
		return &failingConcatWriter{
			writeErr: errors.New("disk full"),
			closeErr: errors.New("close failed"),
		}, nil
	}

	listPath := filepath.Join(t.TempDir(), "concat.txt")
	if err := writeConcatListFile(listPath, []string{"clip1.mp4", "clip2.mp4"}); err != nil {
		t.Fatalf("expected logged non-fatal write/close errors to return nil, got: %v", err)
	}
}

func TestWriteConcatListFile_CreateErrorPropagates(t *testing.T) {
	missingDirPath := filepath.Join(t.TempDir(), "missing-subdir", "concat.txt")
	if err := writeConcatListFile(missingDirPath, []string{"clip1.mp4"}); err == nil {
		t.Fatal("expected create error for missing parent directory")
	}
}

func TestReadMediaErrorBodyString_ErrorAndSuccess(t *testing.T) {
	gotErr := readMediaErrorBodyString(failingReader{err: errors.New("read failed")})
	if !strings.Contains(gotErr, "failed to read body: read failed") {
		t.Fatalf("unexpected error body string: %q", gotErr)
	}

	gotOK := readMediaErrorBodyString(strings.NewReader("bad gateway"))
	if gotOK != "bad gateway" {
		t.Fatalf("expected %q, got %q", "bad gateway", gotOK)
	}
}
