package cli

import (
	"encoding/json"
	"io"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	structuredJSONIndent    = "  "
	structuredJSONErrLabel  = "marshal json"
	structuredYAMLErrLabel  = "marshal yaml"
	structuredErrLabelFmt   = "%s"
	structuredJSONLineBreak = '\n'
)

type structuredEncoder func(v any) ([]byte, error)

type structuredEncoding struct {
	errLabel string
	encode   structuredEncoder
}

var (
	jsonStructuredEncoding = structuredEncoding{errLabel: structuredJSONErrLabel, encode: encodeIndentedJSONLine}
	yamlStructuredEncoding = structuredEncoding{errLabel: structuredYAMLErrLabel, encode: yaml.Marshal}
)

// encodeIndentedJSONLine renders v as two-space indented JSON followed by a newline,
// byte-identical to json.Encoder with SetIndent("", "  ").
func encodeIndentedJSONLine(v any) ([]byte, error) {
	out, err := json.MarshalIndent(v, emptyValue, structuredJSONIndent)
	if err != nil {
		return nil, err
	}
	return append(out, structuredJSONLineBreak), nil
}

// PrintJSON prints v as two-space indented JSON plus a trailing newline through cobra's
// cmd.Print (cmd.OutOrStderr). Marshal failures are wrapped as "marshal json".
func PrintJSON(cmd *cobra.Command, v any) error {
	return printStructured(cmd, v, jsonStructuredEncoding)
}

// PrintYAML prints v as yaml.v3 YAML through cobra's cmd.Print (cmd.OutOrStderr).
// Marshal failures are wrapped as "marshal yaml".
func PrintYAML(cmd *cobra.Command, v any) error {
	return printStructured(cmd, v, yamlStructuredEncoding)
}

// WriteJSON writes v to w as two-space indented JSON plus a trailing newline.
// Encoding and write errors are returned unwrapped.
func WriteJSON(w io.Writer, v any) error {
	return writeStructured(w, v, encodeIndentedJSONLine)
}

// WriteYAML writes v to w as yaml.v3 YAML. Encoding and write errors are returned unwrapped.
func WriteYAML(w io.Writer, v any) error {
	return writeStructured(w, v, yaml.Marshal)
}

func printStructured(cmd *cobra.Command, v any, enc structuredEncoding) error {
	out, err := enc.encode(v)
	if err != nil {
		return errfmt.Newf(structuredErrLabelFmt, enc.errLabel).Wrap(err)
	}
	cmd.Print(string(out))
	return nil
}

func writeStructured(w io.Writer, v any, encode structuredEncoder) error {
	out, err := encode(v)
	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}
