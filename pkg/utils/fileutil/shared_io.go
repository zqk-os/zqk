package fileutil

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
)

const precedingLineWindowBytes = 64 * 1024

// EnsureDirAndEncodeJSONLine creates the parent directory of path and encodes v as one JSON line.
func EnsureDirAndEncodeJSONLine(path string, v any) ([]byte, error) {
	if err := EnsureDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	var lineBuf bytes.Buffer
	if err := json.NewEncoder(&lineBuf).Encode(v); err != nil {
		return nil, err
	}
	return lineBuf.Bytes(), nil
}

// WriteAndClose writes line to f, closes f, and returns the write error before the close error.
func WriteAndClose(f io.WriteCloser, line []byte) error {
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// ReadPrecedingLine reads the line that ends immediately before end.
// It reports false when the read fails without returning any bytes.
func ReadPrecedingLine(f io.ReaderAt, end int64) ([]byte, bool) {
	from := end - precedingLineWindowBytes
	if from < 0 {
		from = 0
	}
	buf := make([]byte, end-from)
	n, err := f.ReadAt(buf, from)
	if err != nil && n == 0 {
		return nil, false
	}
	buf = bytes.TrimRight(buf[:n], "\r\n")
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		buf = buf[i+1:]
	}
	return buf, true
}

// ReadCapped reads p from r without exceeding *remaining, and subtracts the bytes read.
func ReadCapped(r io.Reader, p []byte, remaining *int64) (int, error) {
	if int64(len(p)) > *remaining {
		p = p[:*remaining]
	}
	n, err := r.Read(p)
	*remaining -= int64(n)
	return n, err
}

// WithOpenedFile opens path and calls fn with the open file, closing it when fn returns.
// The result and error returned by fn are returned unchanged. An open failure returns the zero value and the error.
func WithOpenedFile[T any](path string, fn func(f *File) (T, error)) (T, error) {
	f, err := Open(path)
	if err != nil {
		var zero T
		return zero, err
	}
	defer closeQuietly(f)
	return fn(f)
}

// WithJSONLine creates the parent directory of path, encodes v as a JSON line, and passes the line to fn.
func WithJSONLine(path string, v any, fn func(line []byte) error) error {
	line, err := EnsureDirAndEncodeJSONLine(path, v)
	if err != nil {
		return err
	}
	return fn(line)
}

// WalkUpFromCwd walks upward from the current working directory, invoking match on each directory.
// When match returns a result and true, WalkUpFromCwd returns that result.
func WalkUpFromCwd(match func(dir string) (string, bool)) string {
	wd, err := Getwd()
	if err != nil {
		return ""
	}
	dir := wd
	for {
		if result, ok := match(dir); ok {
			return result
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}
