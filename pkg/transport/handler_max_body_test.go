package transport

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewHTTPHandler_MaxBodyBytes_RejectsOversizedPayload(t *testing.T) {
	type ReqType struct {
		Data string `json:"data"`
	}
	type ResType struct {
		OK bool `json:"ok"`
	}

	called := false
	h := NewHTTPHandler(Options{
		HandlerName:  "MaxBodyTest",
		MaxBodyBytes: 32,
	}, func(req Request[ReqType]) (Response[ResType], error) {
		called = true
		return Response[ResType]{StatusCode: http.StatusOK, Body: ResType{OK: true}}, nil
	})

	oversized := `{"data":"` + strings.Repeat("a", 64) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(oversized))
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status %d, got %d (body=%q)", http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
	}
	if called {
		t.Fatalf("handler must not be invoked when request body exceeds MaxBodyBytes")
	}
}

func TestNewHTTPHandler_MaxBodyBytes_ChunkedOversizedPayload(t *testing.T) {
	type ReqType struct {
		Data string `json:"data"`
	}
	type ResType struct {
		OK bool `json:"ok"`
	}

	var gotErr error
	h := NewHTTPHandler(Options{
		HandlerName:  "MaxBodyChunkedTest",
		MaxBodyBytes: 24,
		OnError: func(w http.ResponseWriter, r *http.Request, err error) {
			gotErr = err
			http.Error(w, "too big", http.StatusRequestEntityTooLarge)
		},
	}, func(req Request[ReqType]) (Response[ResType], error) {
		return Response[ResType]{StatusCode: http.StatusOK, Body: ResType{OK: true}}, nil
	})

	oversized := `{"data":"` + strings.Repeat("x", 64) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(oversized))
	req.ContentLength = -1 // simulate chunked transfer encoding
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status %d, got %d", http.StatusRequestEntityTooLarge, w.Code)
	}
	var maxBytesErr *http.MaxBytesError
	if !errors.As(gotErr, &maxBytesErr) {
		t.Fatalf("expected *http.MaxBytesError passed to OnError, got %T (%v)", gotErr, gotErr)
	}
}

func TestNewHTTPHandler_MaxBodyBytes_AllowsWithinLimit(t *testing.T) {
	type ReqType struct {
		Data string `json:"data"`
	}
	type ResType struct {
		Echo string `json:"echo"`
	}

	h := NewHTTPHandler(Options{
		HandlerName:  "MaxBodyAllowTest",
		MaxBodyBytes: 128,
	}, func(req Request[ReqType]) (Response[ResType], error) {
		return Response[ResType]{StatusCode: http.StatusOK, Body: ResType{Echo: req.Payload.Data}}, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewBufferString(`{"data":"ok"}`))
	req.ContentLength = -1
	w := httptest.NewRecorder()
	h(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d (body=%q)", http.StatusOK, w.Code, w.Body.String())
	}
}
