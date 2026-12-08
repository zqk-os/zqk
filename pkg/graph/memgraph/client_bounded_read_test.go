package memgraph

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPClient_ExecuteQuery_RejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 64*1024)
		for i := range chunk {
			chunk[i] = ' '
		}
		written := 0
		for written <= maxMemgraphResponseBytes {
			n, err := w.Write(chunk)
			if err != nil {
				return
			}
			written += n
		}
	}))
	defer srv.Close()

	c := &memgraphClient{
		baseURL:    srv.URL,
		httpClient: srv.Client(),
	}
	_, err := c.executeQuery(context.Background(), "RETURN 1", nil)
	if err == nil {
		t.Fatal("expected error for oversized memgraph response, got nil")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("expected exceeded size error, got: %v", err)
	}
}
