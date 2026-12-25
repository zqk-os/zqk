package federation

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/infrastructure"
	"github.com/zqk-os/zqk/pkg/infrastructure/crypto"
	"github.com/zqk-os/zqk/pkg/objects"
)

type failingPublishSpine struct {
	err error
}

func (s failingPublishSpine) Publish(context.Context, infrastructure.Event) error {
	return s.err
}
func (s failingPublishSpine) Subscribe(context.Context, string, infrastructure.Handler) error {
	return nil
}
func (s failingPublishSpine) Replay(context.Context, int64, infrastructure.Handler) error {
	return nil
}
func (s failingPublishSpine) Close() error {
	return nil
}

func TestBoundaryIdentityResolveKernelID(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	id, err := ResolveKernelID(dir)
	if err != nil {
		t.Fatalf("ResolveKernelID failed: %v", err)
	}
	if !strings.HasPrefix(id, KernelIDPrefix+"-") {
		t.Fatalf("unexpected kernel id prefix: %q", id)
	}
}

func TestBoundaryQueryEngine_ErrorAndSignatureBranches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Exercise DataToSign marshal error fallback and convertJSONValue error paths.
	badResp := QueryResponse{
		RequestID: "QRY-BAD-JSON",
		Status:    objects.ObjectStatusSuccess,
		Result:    map[string]any{"nan": math.NaN()},
	}
	if got := string(badResp.DataToSign()); !strings.Contains(got, "QRY-BAD-JSON") {
		t.Fatalf("unexpected DataToSign output: %q", got)
	}
	if _, err := convertJSONValue[QueryRequest](make(chan int)); err == nil {
		t.Fatal("expected marshal error from convertJSONValue")
	}
	if _, err := convertJSONValue[QueryRequest](map[string]any{"id": 123}); err == nil {
		t.Fatal("expected unmarshal type mismatch from convertJSONValue")
	}

	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair failed: %v", err)
	}

	// RouteQuery spine publish failure and SyncOntology signer failure.
	pubFailEngine := NewFederatedQueryEngine("ker-pub-fail", failingPublishSpine{err: errors.New("publish boom")}, signer)
	if _, err := pubFailEngine.RouteQuery(ctx, "goal", "q"); err == nil {
		t.Fatal("expected RouteQuery publish error")
	}
	syncFailEngine := NewFederatedQueryEngine("ker-sync-fail", &mockSpine{}, failSigner{})
	if err := syncFailEngine.SyncOntology(ctx, map[string]string{"L1": "h1"}); err == nil {
		t.Fatal("expected SyncOntology sign error")
	}

	// HandleQueryRequest invalid payload and response publish failure.
	if err := pubFailEngine.HandleQueryRequest(ctx, infrastructure.Event{
		ObjectID: "QRY-BAD-PAYLOAD",
		Payload:  map[string]any{"id": 123},
	}); err == nil {
		t.Fatal("expected HandleQueryRequest convertJSONValue error")
	}

	req := QueryRequest{
		ID:        "QRY-VALID-PUBFAIL",
		Query:     "q",
		Kind:      "goal",
		SourceID:  "ker-remote",
		PublicKey: signer.PublicKey(),
	}
	sig, err := signer.Sign(req.DataToSign())
	if err != nil {
		t.Fatalf("Sign failed: %v", err)
	}
	req.Signature = sig
	reqPayload, err := convertJSONValue[map[string]any](req)
	if err != nil {
		t.Fatalf("convertJSONValue failed: %v", err)
	}
	if err := pubFailEngine.HandleQueryRequest(ctx, infrastructure.Event{
		ObjectID: req.ID,
		Payload:  reqPayload,
	}); err == nil {
		t.Fatal("expected HandleQueryRequest publish error")
	}
}

func TestBoundaryQueryEngine_IncomingResponsePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	signer, err := crypto.GenerateKeypair()
	if err != nil {
		t.Fatalf("GenerateKeypair failed: %v", err)
	}

	engine := NewFederatedQueryEngine("ker-resp", &mockSpine{}, signer)
	reqID := "QRY-PENDING-1"
	ch := make(chan *QueryResponse, 1)
	engine.mu.Lock()
	engine.pending[reqID] = ch
	engine.mu.Unlock()

	// Malformed payload returns convertJSONValue error.
	if err := engine.handleIncomingResponse(ctx, infrastructure.Event{
		ObjectID: reqID,
		Payload:  map[string]any{"request_id": 42},
	}); err == nil {
		t.Fatal("expected convertJSONValue error on incoming response")
	}

	// Invalid signature logs violation and returns nil without queuing.
	if err := engine.handleIncomingResponse(ctx, infrastructure.Event{
		ObjectID: reqID,
		Payload: map[string]any{
			"request_id": reqID,
			"status":     objects.ObjectStatusSuccess,
			"public_key": signer.PublicKey(),
			"signature":  "invalid-sig",
		},
	}); err != nil {
		t.Fatalf("expected nil on signature violation, got %v", err)
	}
	if len(ch) != 0 {
		t.Fatalf("expected 0 queued responses after signature violation, got %d", len(ch))
	}

	// Valid signed response queues once, second valid response hits non-blocking default branch.
	resp := QueryResponse{
		RequestID: reqID,
		Result:    map[string]any{"ok": true},
		Status:    objects.ObjectStatusSuccess,
		PublicKey: signer.PublicKey(),
	}
	sig, err := signer.Sign(resp.DataToSign())
	if err != nil {
		t.Fatalf("Sign response failed: %v", err)
	}
	resp.Signature = sig
	respPayload, err := convertJSONValue[map[string]any](resp)
	if err != nil {
		t.Fatalf("convertJSONValue response failed: %v", err)
	}

	ev := infrastructure.Event{ObjectID: reqID, Kind: "federated_query", Op: "response", Payload: respPayload}
	if err := engine.handleIncomingResponse(ctx, ev); err != nil {
		t.Fatalf("first handleIncomingResponse failed: %v", err)
	}
	if err := engine.handleIncomingResponse(ctx, ev); err != nil {
		t.Fatalf("second handleIncomingResponse failed: %v", err)
	}
	if len(ch) != 1 {
		t.Fatalf("expected buffered channel len=1, got %d", len(ch))
	}
}

func TestBoundaryLocalCLITransport_SortedFiltersExecution(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "zqk-echo-args")
	writeExec(t, bin, "#!/bin/sh\necho '{\"ok\":true}'\n")
	tr := NewLocalCLITransport(bin)
	raw, err := tr.ExecuteTool(context.Background(), dir, "object_list", map[string]any{
		objects.FieldKeyKind: "goal",
		"filters":            map[string]any{"z_key": "2", "a_key": "1"},
	})
	if err != nil {
		t.Fatalf("ExecuteTool with sorted filters failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed["ok"] != true {
		t.Fatalf("unexpected tool output %q err=%v", string(raw), err)
	}
}
