package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// ErrMalformedJSON indicates a raw JSON line could not be parsed as valid JSON.
// Callers on JSON-RPC transports should emit a -32700 Parse error and keep reading.
var ErrMalformedJSON = errors.New("malformed JSON")

// Transport handles reading and writing MCP messages
// It abstracts the underlying message format (raw JSON vs Content-Length framed)
type Transport interface {
	// ReadMessage reads a single message from the reader
	// Returns: (message bytes, format info, error)
	ReadMessage(reader *bufio.Reader) ([]byte, *MessageFormat, error)

	// WriteMessage writes a message to the writer
	// format determines whether to use headers or raw JSON
	WriteMessage(writer *bufio.Writer, data []byte, format *MessageFormat) error
}

// MessageFormat describes the format of a message
type MessageFormat struct {
	// IsRawJSON is true if the message is raw JSON (no headers)
	// If false, the message uses Content-Length headers
	IsRawJSON bool
}

// DefaultTransport is the default implementation that handles both formats
type DefaultTransport struct {
	writeMu sync.Mutex // serializes atomic frame write + flush on shared writers
}

// NewDefaultTransport creates a new default transport
func NewDefaultTransport() *DefaultTransport {
	return &DefaultTransport{}
}

// ReadMessage reads a message and detects its format
func (t *DefaultTransport) ReadMessage(reader *bufio.Reader) ([]byte, *MessageFormat, error) {
	// Skip leading whitespace
	for {
		b, err := reader.Peek(1)
		if err != nil {
			return nil, nil, err
		}
		if isWhitespace(b[0]) {
			if _, err := reader.ReadByte(); err != nil {
				return nil, nil, err
			}
			continue
		}
		break
	}

	// Peek at first character to determine message format
	first, err := reader.Peek(1)
	if err != nil {
		return nil, nil, err
	}

	// If starts with { or [, it's newline-delimited raw JSON.
	// Read strictly up to '\n' (preserving EOF-without-newline) so a truncated
	// JSON frame never consumes or corrupts subsequent pipelined lines.
	if first[0] == '{' || first[0] == '[' {
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, nil, readErr
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			if readErr != nil {
				return nil, nil, readErr
			}
			return nil, nil, io.EOF
		}
		var raw json.RawMessage
		if unmarshalErr := json.Unmarshal(trimmed, &raw); unmarshalErr != nil {
			return nil, &MessageFormat{IsRawJSON: true}, fmt.Errorf("%w: %w", ErrMalformedJSON, unmarshalErr)
		}
		return raw, &MessageFormat{IsRawJSON: true}, nil
	}

	// Otherwise, it's Content-Length framed
	msg, err := readContentLengthMessage(reader)
	if err != nil {
		return nil, nil, err
	}
	return msg, &MessageFormat{IsRawJSON: false}, nil
}

// WriteMessage writes a message using the specified format.
// Writes the complete frame (payload + delimiter or header + payload) and flushes
// atomically under writeMu so concurrent callers can never interleave bytes or
// emit two JSON-RPC values on the same line.
func (t *DefaultTransport) WriteMessage(writer *bufio.Writer, data []byte, format *MessageFormat) error {
	if writer == nil {
		return errfmt.Errorf("nil writer")
	}
	if format == nil {
		format = &MessageFormat{IsRawJSON: true}
	}

	var frame []byte
	if format.IsRawJSON {
		// Raw JSON: strip any trailing CR/LF and append a single '\n' so the entire
		// newline-delimited JSON-RPC frame is written atomically.
		trimmed := bytes.TrimRight(data, "\r\n")
		var buf bytes.Buffer
		buf.Write(trimmed)
		buf.WriteByte('\n')
		frame = buf.Bytes()
	} else {
		// Content-Length framed: build header + JSON into a single atomic frame.
		header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))
		var buf bytes.Buffer
		buf.WriteString(header)
		buf.Write(data)
		frame = buf.Bytes()
	}

	t.writeMu.Lock()
	defer t.writeMu.Unlock()

	if err := writeAll(writer, frame); err != nil {
		return err
	}
	return writer.Flush()
}

func writeAll(writer *bufio.Writer, data []byte) error {
	written := 0
	for written < len(data) {
		n, err := writer.Write(data[written:])
		if err != nil {
			return errfmt.Newf("short write: wrote %d of %d bytes", written, len(data)).Wrap(err)
		}
		written += n
	}
	return nil
}

// readContentLengthMessage reads a Content-Length framed message
func readContentLengthMessage(reader *bufio.Reader) ([]byte, error) {
	var contentLength = -1
	firstLine := true

	// Read headers until blank line
	for {
		line, err := reader.ReadString('\n')
		if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == emptyValue {
			if err != nil {
				return nil, err
			}
			break
		}

		// Parse header (key: value)
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			if firstLine {
				return nil, fmt.Errorf("%w: unexpected non-JSON line", ErrMalformedJSON)
			}
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		value := strings.TrimSpace(parts[1])
		if firstLine && key != "content-length" && key != "content-type" {
			return nil, fmt.Errorf("%w: unexpected non-JSON line", ErrMalformedJSON)
		}
		firstLine = false
		if key == "content-length" {
			length, convErr := strconv.Atoi(value)
			if convErr != nil {
				return nil, errfmt.Newf("invalid Content-Length value").Wrap(convErr)
			}
			contentLength = length
		}
		if err != nil {
			return nil, err
		}
	}

	if contentLength < 0 {
		return nil, errfmt.Errorf("missing Content-Length header")
	}

	// Read the message body
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, errfmt.Newf("failed to read message body").Wrap(err)
	}

	return body, nil
}

// isWhitespace checks if a byte is whitespace
func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}
