package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

type sampleHandlerReq struct {
	Data string `json:"data"`
}

type sampleHandlerRes struct {
	Result string `json:"result"`
}

func invokeJSONPost(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/test", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func TestNewHTTPHandler_Success(t *testing.T) {
	handle := func(req Request[sampleHandlerReq]) (Response[sampleHandlerRes], error) {
		return Response[sampleHandlerRes]{
			StatusCode: 200,
			Body: sampleHandlerRes{
				Result: req.Payload.Data + "_processed",
			},
			Headers: map[string]string{"X-Custom": "Value"},
		}, nil
	}

	h := NewHTTPHandler(Options{HandlerName: "TestHandler"}, handle)
	w := invokeJSONPost(h, `{"data":"hello"}`)

	if w.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, w.Code)
	}
	if w.Header().Get("X-Custom") != "Value" {
		t.Errorf("expected header X-Custom=Value")
	}

	var resBody sampleHandlerRes
	if err := json.NewDecoder(w.Body).Decode(&resBody); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resBody.Result != "hello_processed" {
		t.Errorf("unexpected result: %s", resBody.Result)
	}
}

func TestNewHTTPHandler_DecodeError(t *testing.T) {
	h := NewHTTPHandler(Options{HandlerName: "TestHandler"}, func(_ Request[sampleHandlerReq]) (Response[sampleHandlerRes], error) {
		return Response[sampleHandlerRes]{StatusCode: 200}, nil
	})
	// Invalid JSON
	w := invokeJSONPost(h, `{"data":`)

	if w.Code != http.StatusBadRequest {
		t.Errorf("expected status %d, got %d", http.StatusBadRequest, w.Code)
	}
}

func TestNewHTTPHandler_HandlerError(t *testing.T) {
	type ReqType struct{}
	type ResType struct{}

	opts := Options{
		HandlerName: "TestHandler",
	}

	handle := func(req Request[ReqType]) (Response[ResType], error) {
		return Response[ResType]{}, errors.New("internal handler error")
	}

	h := NewHTTPHandler(opts, handle)

	req := httptest.NewRequest("GET", "/test", nil)
	w := httptest.NewRecorder()

	h(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("expected status %d, got %d", http.StatusInternalServerError, w.Code)
	}
}
