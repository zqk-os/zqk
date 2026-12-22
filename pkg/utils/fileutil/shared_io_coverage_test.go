package fileutil

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

type failingWriteCloser struct {
	writeErr error
	closeErr error
	closed   bool
	written  []byte
}

func (f *failingWriteCloser) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	f.written = append(f.written, p...)
	return len(p), nil
}

func (f *failingWriteCloser) Close() error {
	f.closed = true
	return f.closeErr
}

type failingReaderAt struct{}

func (failingReaderAt) ReadAt([]byte, int64) (int, error) {
	return 0, errors.New("read failed")
}

func TestSharedIO_JSONLineAndDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "events.jsonl")
	line, err := EnsureDirAndEncodeJSONLine(path, map[string]string{"id": "EVT-1"})
	if err != nil {
		t.Fatal(err)
	}
	if string(line) != "{\"id\":\"EVT-1\"}\n" {
		t.Errorf("encoded line = %q", line)
	}
	if info, err := Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		t.Errorf("parent directory was not created: %v", err)
	}
	if _, err := EnsureDirAndEncodeJSONLine(path, make(chan int)); err == nil {
		t.Error("unsupported JSON value should fail")
	}

	var got []byte
	if err := WithJSONLine(path, []int{1, 2}, func(line []byte) error {
		got = append([]byte(nil), line...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if string(got) != "[1,2]\n" {
		t.Errorf("WithJSONLine line = %q", got)
	}
	wantErr := errors.New("callback failed")
	if err := WithJSONLine(path, "x", func([]byte) error { return wantErr }); !errors.Is(err, wantErr) {
		t.Errorf("callback error = %v", err)
	}
	if err := WithJSONLine(path, make(chan int), func([]byte) error {
		t.Error("callback should not run when encoding fails")
		return nil
	}); err == nil {
		t.Error("encoding failure should be returned")
	}

	blocker := filepath.Join(t.TempDir(), "file")
	if err := WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureDirAndEncodeJSONLine(filepath.Join(blocker, "child", "x.jsonl"), "v"); err == nil {
		t.Error("directory creation under a file should fail")
	}
}

func TestSharedIO_WriteAndClose(t *testing.T) {
	ok := &failingWriteCloser{}
	if err := WriteAndClose(ok, []byte("line\n")); err != nil {
		t.Fatal(err)
	}
	if string(ok.written) != "line\n" || !ok.closed {
		t.Errorf("written=%q closed=%v", ok.written, ok.closed)
	}

	writeErr := errors.New("write failed")
	closeErr := errors.New("close failed")
	bad := &failingWriteCloser{writeErr: writeErr, closeErr: closeErr}
	if err := WriteAndClose(bad, []byte("line")); !errors.Is(err, writeErr) {
		t.Errorf("error = %v, want write error", err)
	}
	if !bad.closed {
		t.Error("file was not closed after write failure")
	}
	closeOnly := &failingWriteCloser{closeErr: closeErr}
	if err := WriteAndClose(closeOnly, []byte("line")); !errors.Is(err, closeErr) {
		t.Errorf("error = %v, want close error", err)
	}
}

func TestSharedIO_ReadPrecedingLine(t *testing.T) {
	content := "first\nsecond\r\nthird\n"
	r := bytes.NewReader([]byte(content))
	got, ok := ReadPrecedingLine(r, int64(len("first\nsecond\r\n")))
	if !ok || string(got) != "second" {
		t.Errorf("preceding line = %q, ok=%v", got, ok)
	}
	got, ok = ReadPrecedingLine(r, int64(len("first\n")))
	if !ok || string(got) != "first" {
		t.Errorf("first line = %q, ok=%v", got, ok)
	}

	long := strings.Repeat("a", precedingLineWindowBytes+10) + "\nlast line\n"
	got, ok = ReadPrecedingLine(bytes.NewReader([]byte(long)), int64(len(long)))
	if !ok || string(got) != "last line" {
		t.Errorf("line after long prefix = %q, ok=%v", got, ok)
	}
	if _, ok := ReadPrecedingLine(failingReaderAt{}, 10); ok {
		t.Error("failed read should report false")
	}
}

func TestSharedIO_ReadCapped(t *testing.T) {
	remaining := int64(3)
	buf := make([]byte, 8)
	n, err := ReadCapped(strings.NewReader("abcdefgh"), buf, &remaining)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || string(buf[:n]) != "abc" || remaining != 0 {
		t.Errorf("capped read n=%d data=%q remaining=%d", n, buf[:n], remaining)
	}

	remaining = 10
	n, err = ReadCapped(strings.NewReader("xy"), buf, &remaining)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 || remaining != 8 {
		t.Errorf("uncapped read n=%d remaining=%d", n, remaining)
	}

	remaining = 4
	if _, err := ReadCapped(strings.NewReader(""), buf, &remaining); !errors.Is(err, io.EOF) {
		t.Errorf("empty reader error = %v, want EOF", err)
	}
}

func TestSharedIO_WithOpenedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opened.txt")
	if err := WriteStandardFile(path, []byte("opened content")); err != nil {
		t.Fatal(err)
	}
	got, err := WithOpenedFile(path, func(f *File) (string, error) {
		data, err := io.ReadAll(f)
		return string(data), err
	})
	if err != nil || got != "opened content" {
		t.Errorf("WithOpenedFile = %q, %v", got, err)
	}

	called := false
	got, err = WithOpenedFile(filepath.Join(t.TempDir(), "missing.txt"), func(*File) (string, error) {
		called = true
		return "unexpected", nil
	})
	if err == nil || got != "" || called {
		t.Errorf("missing file: result=%q err=%v called=%v", got, err, called)
	}
}
