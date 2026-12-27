package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

var errStructuredPrintYAML = errors.New("yaml boom")

type structuredPrintFailingYAML struct{}

func (structuredPrintFailingYAML) MarshalYAML() (any, error) {
	return nil, errStructuredPrintYAML
}

type structuredPrintSample struct {
	ID    string            `json:"id" yaml:"id"`
	Note  string            `json:"note,omitempty" yaml:"note,omitempty"`
	Tags  []string          `json:"tags" yaml:"tags"`
	Attrs map[string]string `json:"attrs,omitempty" yaml:"attrs,omitempty"`
}

func structuredPrintPayloads() map[string]any {
	return map[string]any{
		"nil":         nil,
		"empty map":   map[string]any{},
		"flat map":    map[string]string{"status": "ok", "b": "2", "a": "1"},
		"html escape": map[string]string{"cmd": "a < b && c > d"},
		"slice":       []int{1, 2, 3},
		"struct": structuredPrintSample{
			ID:    "BLI-1",
			Tags:  []string{"x", "y"},
			Attrs: map[string]string{"k": "v"},
		},
		"multiline": map[string]string{"body": "line one\nline two\n"},
		"unicode":   map[string]string{"name": "naïve – ✓"},
	}
}

// legacyCobraJSON mirrors the removed cmd/zqk printJSON helpers.
func legacyCobraJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.MarshalIndent(v, "", "  ")
	require.NoError(t, err)
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "legacy"}
	cmd.SetOut(&buf)
	cmd.Println(string(out))
	return buf.String()
}

// legacyWriterJSON mirrors the removed cmd/zqk/grep writeJSON helper.
func legacyWriterJSON(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(v))
	return buf.String()
}

// legacyYAML mirrors both removed YAML helpers (yaml.Marshal and yaml.NewEncoder).
func legacyYAML(t *testing.T, v any) (marshaled, encoded string) {
	t.Helper()
	out, err := yaml.Marshal(v)
	require.NoError(t, err)
	var buf bytes.Buffer
	require.NoError(t, yaml.NewEncoder(&buf).Encode(v))
	return string(out), buf.String()
}

func printToBuffer(t *testing.T, print func(*cobra.Command, any) error, v any) string {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{Use: "test"}
	cmd.SetOut(&buf)
	require.NoError(t, print(cmd, v))
	return buf.String()
}

func writeToBuffer(t *testing.T, write func(*bytes.Buffer, any) error, v any) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, write(&buf, v))
	return buf.String()
}

func TestStructuredPrint_ByteParityWithLegacyPrinters(t *testing.T) {
	for name, payload := range structuredPrintPayloads() {
		t.Run(name, func(t *testing.T) {
			wantMarshaledYAML, wantEncodedYAML := legacyYAML(t, payload)
			assert.Equal(t, legacyCobraJSON(t, payload), printToBuffer(t, PrintJSON, payload))
			assert.Equal(t, wantMarshaledYAML, printToBuffer(t, PrintYAML, payload))
			assert.Equal(t, legacyWriterJSON(t, payload), writeToBuffer(t, func(b *bytes.Buffer, v any) error { return WriteJSON(b, v) }, payload))
			assert.Equal(t, wantEncodedYAML, writeToBuffer(t, func(b *bytes.Buffer, v any) error { return WriteYAML(b, v) }, payload))
		})
	}
}

func TestStructuredPrint_Errors(t *testing.T) {
	var sink bytes.Buffer
	cases := []struct {
		name        string
		run         func() error
		wantContain string
		wantNoLabel bool
	}{
		{name: "PrintJSON wraps marshal error", run: func() error { return PrintJSON(&cobra.Command{}, make(chan int)) }, wantContain: structuredJSONErrLabel},
		{name: "PrintYAML wraps marshal error", run: func() error { return PrintYAML(&cobra.Command{}, structuredPrintFailingYAML{}) }, wantContain: structuredYAMLErrLabel},
		{name: "WriteJSON returns raw error", run: func() error { return WriteJSON(&sink, make(chan int)) }, wantContain: "unsupported type", wantNoLabel: true},
		{name: "WriteYAML returns raw error", run: func() error { return WriteYAML(&sink, structuredPrintFailingYAML{}) }, wantContain: errStructuredPrintYAML.Error(), wantNoLabel: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantContain)
			if tc.wantNoLabel {
				assert.NotContains(t, err.Error(), "marshal ")
			}
		})
	}
	assert.Empty(t, sink.String())
}

func TestStructuredPrint_RoutesToCobraOutWriterNotErrWriter(t *testing.T) {
	cases := []struct {
		name  string
		print func(*cobra.Command, any) error
	}{
		{name: "json", print: PrintJSON},
		{name: "yaml", print: PrintYAML},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var outBuf, errBuf bytes.Buffer
			cmd := &cobra.Command{Use: "test"}
			cmd.SetOut(&outBuf)
			cmd.SetErr(&errBuf)
			require.NoError(t, tc.print(cmd, map[string]string{"status": "ok"}))
			assert.Contains(t, outBuf.String(), "status")
			assert.Empty(t, errBuf.String())
		})
	}
}
