package testing

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ScenarioWriter writes test scenarios to YAML files
type ScenarioWriter struct {
	indent int // YAML indentation (default 2)
}

// NewScenarioWriter creates a new scenario writer
func NewScenarioWriter() *ScenarioWriter {
	return &ScenarioWriter{
		indent: 2, // Default YAML indentation
	}
}

func (sw *ScenarioWriter) effectiveIndent() int {
	if sw == nil || sw.indent <= 0 {
		return 2
	}
	return sw.indent
}

// Write writes a scenario to an io.Writer as YAML.
func (sw *ScenarioWriter) Write(scenario *TestScenario, writer io.Writer) error {
	if scenario == nil {
		return errfmt.Errorf("scenario cannot be nil")
	}
	if writer == nil {
		return errfmt.Errorf("writer cannot be nil")
	}
	encoder := yaml.NewEncoder(writer)
	encoder.SetIndent(sw.effectiveIndent())
	defer encoder.Close()

	if err := encoder.Encode(scenario); err != nil {
		return errfmt.Newf("failed to encode scenario to YAML").Wrap(err)
	}

	return nil
}

// WriteToFile writes a scenario atomically to a YAML file
func (sw *ScenarioWriter) WriteToFile(scenario *TestScenario, filePath string) error {
	if scenario == nil {
		return errfmt.Errorf("scenario cannot be nil")
	}
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return errfmt.Errorf("file path cannot be empty")
	}
	data, err := sw.WriteToBytes(scenario)
	if err != nil {
		return errfmt.Newf("failed to write scenario to file").Wrap(err)
	}
	// Ensure directory exists
	dir := filepath.Dir(filePath)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		return errfmt.Errorf("failed to create directory %s: %w", dir, err)
	}
	if err := fileutil.WriteStandardFile(filePath, data); err != nil {
		return errfmt.Errorf("failed to write file %s: %w", filePath, err)
	}
	return nil
}

// WriteToBytes writes a scenario to a byte slice
func (sw *ScenarioWriter) WriteToBytes(scenario *TestScenario) ([]byte, error) {
	if scenario == nil {
		return nil, errfmt.Errorf("scenario cannot be nil")
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(sw.effectiveIndent())
	defer encoder.Close()

	if err := encoder.Encode(scenario); err != nil {
		return nil, errfmt.Newf("failed to encode scenario to YAML").Wrap(err)
	}

	return buf.Bytes(), nil
}

// WriteString writes a scenario to a string
func (sw *ScenarioWriter) WriteString(scenario *TestScenario) (string, error) {
	data, err := sw.WriteToBytes(scenario)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
