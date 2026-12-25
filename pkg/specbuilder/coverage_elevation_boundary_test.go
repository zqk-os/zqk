// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package specbuilder

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	boundaryEndpointURL  = "https://example.com/v1/resource"
	boundaryHeaderKey    = "X-Boundary-Auth"
	boundaryHeaderVal    = "token-ok"
	boundaryServiceLabel = "boundary-service"
)

type errReadCloser struct {
	readErr  error
	closeErr error
	closed   atomic.Bool
}

func (e *errReadCloser) Read(_ []byte) (int, error) {
	return 0, e.readErr
}

func (e *errReadCloser) Close() error {
	e.closed.Store(true)
	return e.closeErr
}

func executeBoundaryRoundTrip(t *testing.T, rt http.RoundTripper, ctx context.Context) (*http.Request, *http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, boundaryEndpointURL, nil)
	require.NoError(t, err)

	resp, err := rt.RoundTrip(req)
	return req, resp, err
}

func assertOKBoundaryRoundTrip(t *testing.T, rt http.RoundTripper, wantStatus int) *http.Request {
	t.Helper()
	req, resp, err := executeBoundaryRoundTrip(t, rt, context.Background())
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, wantStatus, resp.StatusCode)
	return req
}

func TestRedactRequestURL_NilRequestAndNilURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  *http.Request
	}{
		{name: "nil_request", req: nil},
		{name: "nil_url", req: &http.Request{Method: http.MethodGet}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, redactRequestURL(tc.req))
		})
	}
}

func TestDrainAndCloseBody_NilAndErrorPaths(t *testing.T) {
	t.Parallel()

	drainAndCloseBody(nil)
	drainAndCloseBody(&http.Response{StatusCode: http.StatusServiceUnavailable})

	badBody := &errReadCloser{
		readErr:  errors.New("injected body read error"),
		closeErr: errors.New("injected body close error"),
	}
	drainAndCloseBody(&http.Response{
		StatusCode: http.StatusBadGateway,
		Body:       badBody,
	})
	assert.True(t, badBody.closed.Load())
}

func TestResiliencyTransport_DefaultRetriesAndPreCancelledContext(t *testing.T) {
	t.Parallel()

	t.Run("zero_max_retries_defaults_to_single_attempt", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(http.NoBody),
			}, nil
		})

		rt := newResiliencyTransport(base, RetryPolicy{MaxRetries: 0, Backoff: 0})
		req := assertOKBoundaryRoundTrip(t, rt, http.StatusServiceUnavailable)
		require.NotNil(t, req)
		assert.Equal(t, int32(1), attempts.Load())
	})

	t.Run("pre_cancelled_context_short_circuits_before_roundtrip", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		base := roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			attempts.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		rt := newResiliencyTransport(base, RetryPolicy{MaxRetries: 3, Backoff: 0})
		_, resp, err := executeBoundaryRoundTrip(t, rt, ctx)
		assert.Nil(t, resp)
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, int32(0), attempts.Load())
	})
}

func TestAuthTransport_SkipsNilStrategiesAndAppliesRemaining(t *testing.T) {
	t.Parallel()

	var observedHeader string
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		observedHeader = req.Header.Get(boundaryHeaderKey)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})

	strategy := &dummyAuthStrategy{headerKey: boundaryHeaderKey, headerVal: boundaryHeaderVal}
	rt := newAuthTransport(base, []AuthStrategy{nil, strategy, nil})

	req := assertOKBoundaryRoundTrip(t, rt, http.StatusOK)
	assert.Equal(t, boundaryHeaderVal, observedHeader)
	assert.Empty(t, req.Header.Get(boundaryHeaderKey), "original request headers must remain untouched")

	nilRespTelemetry := newTelemetryTransport(roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, nil
	}), boundaryServiceLabel)
	resp, err := nilRespTelemetry.RoundTrip(req)
	require.NoError(t, err)
	assert.Nil(t, resp)
}
