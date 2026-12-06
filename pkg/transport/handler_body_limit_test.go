package transport

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewHTTPHandler_EnforcesMaxBodyBytes(t *testing.T) {
	t.Parallel()
	type ReqType struct {
		Data string `json:"data"`
	}
	type ResType struct {
		OK bool `json:"ok"`
	}

	called := false
	h := NewHTTPHandler(Options{
		HandlerName:  "BoundedHandler",
		MaxBodyBytes: 32,
	}, func(_ Request[ReqType]) (Response[ResType], error) {
		called = true
		return Response[ResType]{StatusCode: http.StatusOK, Body: ResType{OK: true}}, nil
	})

	oversized := `{"data":"` + strings.Repeat("a", 128) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/bounded", bytes.NewBufferString(oversized))
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status %d for oversized payload, got %d", http.StatusRequestEntityTooLarge, w.Code)
	}
	if called {
		t.Fatalf("handler must not be invoked when request body exceeds MaxBodyBytes")
	}
}

func TestNewHTTPHandler_DecodesChunkedUnknownContentLength(t *testing.T) {
	t.Parallel()
	type ReqType struct {
		Data string `json:"data"`
	}
	type ResType struct {
		Echo string `json:"echo"`
	}

	h := NewHTTPHandler(Options{HandlerName: "ChunkedHandler"}, func(req Request[ReqType]) (Response[ResType], error) {
		return Response[ResType]{StatusCode: http.StatusOK, Body: ResType{Echo: req.Payload.Data}}, nil
	})

	// Simulate chunked transfer encoding where ContentLength == -1.
	req := httptest.NewRequest(http.MethodPost, "/chunked", io.NopCloser(strings.NewReader(`{"data":"chunked-ok"}`)))
	req.ContentLength = -1
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200 for chunked body, got %d (%s)", w.Code, w.Body.String())
	}
	var res ResType
	if err := json.NewDecoder(w.Body).Decode(&res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.Echo != "chunked-ok" {
		t.Fatalf("expected echo=chunked-ok, got %q", res.Echo)
	}
}
