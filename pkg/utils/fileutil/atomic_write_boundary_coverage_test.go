package fileutil

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

type faultAtomicTempFile struct {
	file     *File
	writeErr error
	chmodErr error
	syncErr  error
	closeErr error
	closed   bool
}

func (f *faultAtomicTempFile) Name() string {
	return f.file.Name()
}

func (f *faultAtomicTempFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return f.file.Write(p)
}

func (f *faultAtomicTempFile) Chmod(mode FileMode) error {
	if f.chmodErr != nil {
		return f.chmodErr
	}
	return f.file.Chmod(mode)
}

func (f *faultAtomicTempFile) Sync() error {
	if f.syncErr != nil {
		return f.syncErr
	}
	return f.file.Sync()
}

func (f *faultAtomicTempFile) Close() error {
	f.closed = true
	realErr := f.file.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return realErr
}

func TestWriteFileAtomicWithTemp_FaultInjectionCleansUpTempFile(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("injected io failure")
	cases := []struct {
		name      string
		wantText  string
		configure func(*faultAtomicTempFile)
	}{
		{
			name:      "write_error",
			wantText:  "write temp file",
			configure: func(f *faultAtomicTempFile) { f.writeErr = sentinel },
		},
		{
			name:      "chmod_error",
			wantText:  "chmod temp file",
			configure: func(f *faultAtomicTempFile) { f.chmodErr = sentinel },
		},
		{
			name:      "sync_error",
			wantText:  "sync temp file",
			configure: func(f *faultAtomicTempFile) { f.syncErr = sentinel },
		},
		{
			name:      "close_error",
			wantText:  "close temp file",
			configure: func(f *faultAtomicTempFile) { f.closeErr = sentinel },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			target := filepath.Join(dir, "state.json")
			var stub *faultAtomicTempFile

			err := writeFileAtomicWithTemp(target, []byte("payload"), SecureFilePerm, func(d, pattern string) (atomicTempFile, error) {
				realFile, createErr := CreateTemp(d, pattern)
				if createErr != nil {
					return nil, createErr
				}
				stub = &faultAtomicTempFile{file: realFile}
				tc.configure(stub)
				return stub, nil
			})
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantText)
			}
			if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), tc.wantText) {
				t.Fatalf("unexpected error: %v (want %q wrapping sentinel)", err, tc.wantText)
			}
			if stub == nil || !stub.closed {
				t.Fatal("expected temp file to be closed on failure")
			}
			entries, readErr := ReadDir(dir)
			if readErr != nil {
				t.Fatalf("ReadDir failed: %v", readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("expected temp file cleanup leaving 0 entries, got %d", len(entries))
			}
		})
	}
}
