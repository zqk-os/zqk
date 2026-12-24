// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package hivemind_test

import (
	"context"
	"errors"
	stdsync "sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/hivemind"
	"github.com/zqk-os/zqk/pkg/infrastructure"
)

type failingSigner struct{}

func (failingSigner) Sign(_ []byte) (string, error) { return "", errors.New("sign failure") }
func (failingSigner) PublicKey() string             { return "pub-fail" }

type failingSpine struct {
	infrastructure.SpinalSpine
}

func (failingSpine) Publish(_ context.Context, _ infrastructure.Event) error {
	return errors.New("publish failure")
}

type shortSigner struct{}

func (shortSigner) Sign(_ []byte) (string, error) { return "abc", nil }
func (shortSigner) PublicKey() string             { return "pub-short" }

type nilResultGraphConn struct {
	provider.GraphConnection
	res *provider.QueryResult
}

func (c nilResultGraphConn) ExecuteVectorQuery(_ context.Context, _ provider.VectorQuery) (*provider.QueryResult, error) {
	return c.res, nil
}

func TestActivityLog_ShortSignatureNilSpineNegativeNAndConcurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Nil receiver guards.
	var nilLog *hivemind.ActivityLog
	nilLog.Pulse(ctx, "src", "cat", "msg", nil)
	if got := nilLog.GetRecent(5); got != nil {
		t.Fatalf("expected nil from nil receiver GetRecent, got %v", got)
	}

	// Short signature (<8 chars) + nil spine must not panic.
	al := hivemind.NewActivityLog(nil, shortSigner{})
	al.Pulse(ctx, "src", "cat", "short sig msg", nil)
	if got := al.GetRecent(-1); got != nil {
		t.Fatalf("expected nil for negative n, got %v", got)
	}
	if got := al.GetRecent(0); got != nil {
		t.Fatalf("expected nil for zero n, got %v", got)
	}

	recent := al.GetRecent(1)
	if len(recent) != 1 || recent[0].Signature != "abc" {
		t.Fatalf("unexpected recent: %+v", recent)
	}
	// Mutating returned slice must not affect internal log slice.
	recent[0].Message = "mutated"
	if again := al.GetRecent(1); len(again) != 1 || again[0].Message != "short sig msg" {
		t.Fatalf("internal log mutated via returned slice: %+v", again)
	}

	// Concurrent Pulse + GetRecent under -race.
	var wg stdsync.WaitGroup
	for i := 0; i < 4; i++ {
		goroutinelabels.NewGoroutine("hivemind_activity_race", "concurrent activity log test").WithWaitGroup(&wg).StartSimple(func() {
			for j := 0; j < 25; j++ {
				al.Pulse(ctx, "worker", "cat", "msg", nil)
				if got := al.GetRecent(5); len(got) == 0 {
					t.Errorf("expected non-empty recent events during concurrent pulse")
				}
			}
		})
	}
	wg.Wait()

	// Exercise nil signer, marshal error, sign error, and spine publish error paths without panicking.
	unsignedLog := hivemind.NewActivityLog(nil, nil)
	unsignedLog.Pulse(ctx, "src", "cat", "unsigned msg", nil)
	if got := unsignedLog.GetRecent(1); len(got) != 1 || got[0].Signature != "" {
		t.Fatalf("expected 1 unsigned event with nil signer, got %+v", got)
	}

	errLog := hivemind.NewActivityLog(failingSpine{}, failingSigner{})
	errLog.Pulse(ctx, "src", "cat", "marshal fail", map[string]any{"bad": make(chan int)})
	errLog.Pulse(ctx, "src", "cat", "sign fail", map[string]any{"ok": true})
	if got := errLog.GetRecent(2); len(got) != 2 || got[0].Signature != "" || got[1].Signature != "" {
		t.Fatalf("expected 2 unsigned events on signer/marshal failure, got %+v", got)
	}
}

func TestDynamicQueryRouter_NilGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var nilRouter *hivemind.DynamicQueryRouter
	if _, err := nilRouter.RouteHybridQuery(ctx, []float32{1}, 5, hivemind.HybridConstraints{}); err == nil {
		t.Fatalf("expected error on nil router")
	}

	noConn := hivemind.NewDynamicQueryRouter(nil, hivemind.RouterConfig{})
	if _, err := noConn.RouteHybridQuery(ctx, []float32{1}, 5, hivemind.HybridConstraints{}); err == nil {
		t.Fatalf("expected error on nil graphConn")
	}

	nilRes := hivemind.NewDynamicQueryRouter(nilResultGraphConn{}, hivemind.RouterConfig{})
	res, err := nilRes.RouteHybridQuery(ctx, []float32{1}, 5, hivemind.HybridConstraints{})
	if err != nil || res != nil {
		t.Fatalf("expected nil, nil for nil QueryResult; got %v, %v", res, err)
	}

	noScoreRes := hivemind.NewDynamicQueryRouter(nilResultGraphConn{
		res: &provider.QueryResult{Rows: []map[string]any{{"id": "row-no-score"}}},
	}, hivemind.RouterConfig{})
	got, err := noScoreRes.RouteHybridQuery(ctx, []float32{1}, 5, hivemind.HybridConstraints{})
	if err != nil || len(got) != 1 || got[0].Score != 0 {
		t.Fatalf("expected 1 zero-scored result, got %+v, err=%v", got, err)
	}
}
