package yaml

import (
	"bytes"
	"io"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// YAMLWriter is a generic YAML writer for artifacts
type YAMLWriter[T any] struct {
	indent int
}

// NewYAMLWriter creates a new YAML writer
func NewYAMLWriter[T any]() *YAMLWriter[T] {
	return &YAMLWriter[T]{
		indent: 2, // Default YAML indentation
	}
}

// SetIndent sets the YAML indentation (default 2)
func (yw *YAMLWriter[T]) SetIndent(indent int) {
	yw.indent = indent
}

// Write implements core.Writer
func (yw *YAMLWriter[T]) Write(artifact T, writer io.Writer) error {
	if writer == nil {
		return errfmt.Errorf("yaml writer target is nil")
	}
	indent := 2
	if yw != nil && yw.indent > 0 {
		indent = yw.indent
	}
	encoder := yaml.NewEncoder(writer)
	encoder.SetIndent(indent)

	if err := encoder.Encode(artifact); err != nil {
		_ = encoder.Close()
		return errfmt.Newf("failed to encode to YAML").Wrap(err)
	}
	if err := encoder.Close(); err != nil {
		return errfmt.Newf("failed to finalize YAML encoding").Wrap(err)
	}

	return nil
}

// WriteToFile implements core.Writer
func (yw *YAMLWriter[T]) WriteToFile(artifact T, filePath string) error {
	// Ensure directory exists
	dir := filepath.Dir(filePath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	data, err := yw.WriteToBytes(artifact)
	if err != nil {
		return err
	}

	if err := fileutil.WriteFileAtomic(filePath, data, paths.FilePerm644); err != nil {
		return errfmt.Errorf("failed to write file %s: %w", filePath, err)
	}

	return nil
}

// WriteToBytes implements core.Writer
func (yw *YAMLWriter[T]) WriteToBytes(artifact T) ([]byte, error) {
	var buf bytes.Buffer
	if err := yw.Write(artifact, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WriteToString implements core.Writer
func (yw *YAMLWriter[T]) WriteToString(artifact T) (string, error) {
	data, err := yw.WriteToBytes(artifact)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
