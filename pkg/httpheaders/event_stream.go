package httpheaders

import "net/http"

// SetEventStreamHeaders sets the response headers used by server-sent event streams.
func SetEventStreamHeaders(header http.Header) {
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
}
