package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type safetyTestPayload struct {
	Message string `json:"message"`
}

func TestNewHTTPHandlerDecodesChunkedBodyAndDefaultsStatus(t *testing.T) {
	t.Parallel()

	h := NewHTTPHandler[safetyTestPayload, safetyTestPayload](Options{
		HandlerName: "chunked-test",
	}, func(req Request[safetyTestPayload]) (Response[safetyTestPayload], error) {
		return Response[safetyTestPayload]{
			Body: safetyTestPayload{Message: req.Payload.Message},
		}, nil
	})

	req := httptest.NewRequest(http.MethodPost, "/echo", io.NopCloser(strings.NewReader(`{"message":"chunked-ok"}`)))
	req.ContentLength = -1 // simulate chunked transfer encoding
	rr := httptest.NewRecorder()

	h(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status 200 for zero StatusCode, got %d", rr.Code)
	}
	var resp safetyTestPayload
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Message != "chunked-ok" {
		t.Fatalf("expected decoded chunked message 'chunked-ok', got %q", resp.Message)
	}
}

func TestNewHTTPHandlerRejectsOversizedBody(t *testing.T) {
	t.Parallel()

	h := NewHTTPHandler[safetyTestPayload, safetyTestPayload](Options{
		HandlerName:  "limit-test",
		MaxBodyBytes: 32,
	}, func(req Request[safetyTestPayload]) (Response[safetyTestPayload], error) {
		return Response[safetyTestPayload]{StatusCode: http.StatusOK, Body: req.Payload}, nil
	})

	oversized := `{"message":"` + strings.Repeat("a", 128) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/limit", strings.NewReader(oversized))
	rr := httptest.NewRecorder()

	h(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status 413 for oversized body, got %d (body=%q)", rr.Code, rr.Body.String())
	}
}

func TestTransportHandlersFailClosedOnNilHandle(t *testing.T) {
	t.Parallel()

	httpH := NewHTTPHandler[safetyTestPayload, safetyTestPayload](Options{HandlerName: "nil-http"}, nil)
	rr := httptest.NewRecorder()
	httpH(rr, httptest.NewRequest(http.MethodGet, "/nil", nil))
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for nil HTTP handler, got %d", rr.Code)
	}

	ftpH := NewFTPHandler[string, string](FTPOptions{HandlerName: "nil-ftp"}, nil)
	ftpRes, ftpErr := ftpH(FTPRequest[string]{Context: context.Background(), Command: "LIST"})
	if ftpErr == nil {
		t.Fatal("expected error for nil FTP handler")
	}
	if ftpRes.Code != 500 {
		t.Fatalf("expected FTP code 500, got %d", ftpRes.Code)
	}

	rpcH := NewRPCHandler[string, string](RPCOptions{HandlerName: "nil-rpc"}, nil)
	if _, rpcErr := rpcH(context.Background(), "ping"); rpcErr == nil {
		t.Fatal("expected error for nil RPC handler")
	}
}
