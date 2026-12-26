package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
)

// newLoopbackRequest builds a test request whose Host is loopback, matching
// requests sent to the local feed server. Tests that exercise host rejection
// set req.Host explicitly after construction.
func newLoopbackRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	if req.Host == "example.com" {
		req.Host = "127.0.0.1"
	}
	return req
}
