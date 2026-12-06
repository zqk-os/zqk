// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package agentdelivery

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type countingZeroReader struct {
	read int64
}

func (r *countingZeroReader) Read(p []byte) (int, error) {
	r.read += int64(len(p))
	return len(p), nil
}

func (r *countingZeroReader) Close() error { return nil }

func TestHTTPDelivery_BoundedDrainNilRespAndCRLFBearer(t *testing.T) {
	t.Run("bounded_drain", func(t *testing.T) {
		body := &countingZeroReader{}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       body,
		}
		res, err := finishHTTPDelivery("https://example.invalid/hook", resp)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.HTTPStatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", res.HTTPStatusCode)
		}
		if body.read > maxHTTPDeliveryDrainBytes {
			t.Fatalf("expected bounded drain <= %d bytes, drained %d", maxHTTPDeliveryDrainBytes, body.read)
		}
	})

	t.Run("nil_response", func(t *testing.T) {
		if _, err := finishHTTPDelivery("https://example.invalid/hook", nil); err == nil {
			t.Fatal("expected error for nil http response")
		}
	})

	t.Run("crlf_bearer_rejected", func(t *testing.T) {
		if _, err := newHTTPDeliveryPOSTRequest(nil, "https://example.invalid/hook", []byte("{}"), "tok\r\nX-Injected: 1"); err == nil || !strings.Contains(err.Error(), "CR or LF") {
			t.Fatalf("expected CR/LF rejection error, got: %v", err)
		}
	})

	t.Run("nil_ctx_defaults_cleanly", func(t *testing.T) {
		//nolint:staticcheck // intentionally testing nil context safety guard
		req, err := newHTTPDeliveryPOSTRequest(nil, "https://example.invalid/hook", []byte("{}"), "valid-tok")
		if err != nil {
			t.Fatalf("expected nil ctx to default cleanly, got: %v", err)
		}
		if req.Header.Get("Authorization") != "Bearer valid-tok" {
			t.Fatalf("unexpected Authorization header: %q", req.Header.Get("Authorization"))
		}
	})
}

var _ io.ReadCloser = (*countingZeroReader)(nil)
