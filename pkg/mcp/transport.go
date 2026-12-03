package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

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
	decMu     sync.Mutex
	dec       *json.Decoder
	decReader *bufio.Reader // decoder is bound to this reader; never reuse across readers
	writeMu   sync.Mutex    // serializes atomic frame write + flush on shared writers
}

// NewDefaultTransport creates a new default transport
func NewDefaultTransport() *DefaultTransport {
	return &DefaultTransport{}
}

// bufferedFirstNonWhitespace inspects any bytes already buffered inside dec
// (from an earlier read-ahead) without advancing dec's cursor.
func bufferedFirstNonWhitespace(dec *json.Decoder) byte {
	if dec == nil {
		return 0
	}
	bufReader := dec.Buffered()
	if bufReader == nil {
		return 0
	}
	var b [1]byte
	for {
		n, err := bufReader.Read(b[:])
		if n > 0 && !isWhitespace(b[0]) {
			return b[0]
		}
		if err != nil {
			return 0
		}
	}
}

// ReadMessage reads a message and detects its format
func (t *DefaultTransport) ReadMessage(reader *bufio.Reader) ([]byte, *MessageFormat, error) {
	// If an existing json.Decoder for this reader already buffered the start of
	// the next raw JSON message (e.g., pipelined notifications/initialized +
	// tools/list arriving in the same Read), decode from it directly instead of
	// blocking on reader.Peek(1).
	t.decMu.Lock()
	if t.dec != nil && t.decReader == reader {
		if first := bufferedFirstNonWhitespace(t.dec); first == '{' || first == '[' {
			var raw json.RawMessage
			err := t.dec.Decode(&raw)
			t.decMu.Unlock()
			if err != nil {
				return nil, nil, errfmt.Newf("failed to decode raw JSON").Wrap(err)
			}
			return raw, &MessageFormat{IsRawJSON: true}, nil
		}
	}
	t.decMu.Unlock()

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

	// If starts with { or [, it's raw JSON
	if first[0] == '{' || first[0] == '[' {
		// json.Decoder buffers; one decoder per reader. Sharing a Decoder across
		// stdin + TCP (proxy) races and panics inside encoding/json.
		t.decMu.Lock()
		if t.dec == nil || t.decReader != reader {
			t.dec = json.NewDecoder(reader)
			t.decReader = reader
		}
		var raw json.RawMessage
		err := t.dec.Decode(&raw)
		t.decMu.Unlock()
		if err != nil {
			return nil, nil, errfmt.Newf("failed to decode raw JSON").Wrap(err)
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
		frame = make([]byte, len(trimmed)+1)
		copy(frame, trimmed)
		frame[len(trimmed)] = '\n'
	} else {
		// Content-Length framed: build header + JSON into a single atomic frame.
		header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(data))
		frame = make([]byte, len(header)+len(data))
		copy(frame, header)
		copy(frame[len(header):], data)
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

	// Read headers until blank line
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == emptyValue {
			break
		}

		// Parse header (key: value)
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(parts[0]))
		value := strings.TrimSpace(parts[1])
		if key == "content-length" {
			length, err := strconv.Atoi(value)
			if err != nil {
				return nil, errfmt.Newf("invalid Content-Length value").Wrap(err)
			}
			contentLength = length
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
